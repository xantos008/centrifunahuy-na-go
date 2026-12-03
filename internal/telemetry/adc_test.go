// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package telemetry

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	metricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	adcFixtureToken   = "local-development-access-token"
	adcFixtureRefresh = "local-development-refresh-token"
	adcFixtureMetric  = "adc_fixture_gauge"
	adcFixtureSpan    = "adc-fixture-span"
	adcFixturePoints  = 401
)

func TestADCAuthenticatesMetricsAndTraces(t *testing.T) {
	for _, protocol := range []string{"http/protobuf", "grpc"} {
		t.Run(protocol, func(t *testing.T) {
			sink := newADCFixture(t, protocol, nil)
			registry := prometheus.NewRegistry()
			gauge := prometheus.NewGaugeVec(
				prometheus.GaugeOpts{Name: adcFixtureMetric, Help: "Local ADC fixture gauge."}, []string{"sample"},
			)
			for i := range adcFixturePoints {
				gauge.WithLabelValues(strconv.Itoa(i)).Set(float64(i))
			}
			registry.MustRegister(gauge)

			// Startup can supply a bounded context. A token request on the first
			// export must still work after that context ends.
			setupCtx, cancelSetup := context.WithCancel(context.WithValue(context.Background(), oauth2.HTTPClient, sink.server.Client()))
			defer cancelSetup()
			shutdown, err := Setup(setupCtx, configtypes.OpenTelemetry{
				Enabled: true, Metrics: true, GoogleCloudADCAuth: true,
			}, "adc-node", registry)
			require.NoError(t, err)
			cancelSetup()

			_, span := otel.Tracer("adc-fixture").Start(context.Background(), adcFixtureSpan)
			span.End()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			require.NoError(t, shutdown(ctx))

			require.Positive(t, sink.exchanges.Load(), "ADC must obtain a token from the local issuer")
			require.Len(t, sink.metrics, 3, "the Google Cloud limit is 200 metric data points per request")
			values := make(map[string]float64, adcFixturePoints)
			for range len(sink.metrics) {
				metrics := <-sink.metrics
				require.Len(t, metrics.GetResourceMetrics(), 1)
				ms := metrics.GetResourceMetrics()[0].GetScopeMetrics()
				require.Len(t, ms, 1)
				require.Len(t, ms[0].GetMetrics(), 1)
				m := ms[0].GetMetrics()[0]
				require.Equal(t, adcFixtureMetric, m.GetName())
				points := m.GetGauge().GetDataPoints()
				require.NotEmpty(t, points)
				require.LessOrEqual(t, len(points), 200)
				for _, pt := range points {
					require.Len(t, pt.GetAttributes(), 1)
					attr := pt.GetAttributes()[0]
					require.Equal(t, "sample", attr.GetKey())
					sample := attr.GetValue().GetStringValue()
					require.NotContains(t, values, sample)
					values[sample] = pt.GetAsDouble()
				}
			}
			require.Len(t, values, adcFixturePoints)
			for i := range adcFixturePoints {
				sample := strconv.Itoa(i)
				require.Contains(t, values, sample)
				require.InDelta(t, i, values[sample], 0)
			}
			select {
			case traces := <-sink.traces:
				require.NotEmpty(t, traces.GetResourceSpans())
				scopes := traces.GetResourceSpans()[0].GetScopeSpans()
				require.NotEmpty(t, scopes)
				require.Len(t, scopes[0].GetSpans(), 1)
				require.Equal(t, adcFixtureSpan, scopes[0].GetSpans()[0].GetName())
			default:
				t.Fatal("collector received no authenticated traces")
			}
		})
	}
}

func TestADCRejectsPlaintextHTTPBeforeTokenExchange(t *testing.T) {
	sink := newADCFixture(t, "http/protobuf", nil)
	var plaintextRequests atomic.Int64
	plaintext := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plaintextRequests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(plaintext.Close)
	endpoint := "https://" + plaintext.Listener.Addr().String()
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", endpoint+"/v1/metrics")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", endpoint+"/v1/traces")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_CERTIFICATE", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_CERTIFICATE", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_INSECURE", "true")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_INSECURE", "true")

	registry := prometheus.NewRegistry()
	registry.MustRegister(prometheus.NewGauge(prometheus.GaugeOpts{Name: adcFixtureMetric, Help: "Local ADC fixture gauge."}))
	setupCtx := context.WithValue(context.Background(), oauth2.HTTPClient, sink.server.Client())
	shutdown, err := Setup(setupCtx, configtypes.OpenTelemetry{
		Enabled: true, Metrics: true, GoogleCloudADCAuth: true,
	}, "adc-node", registry)
	require.NoError(t, err)
	_, span := otel.Tracer("adc-fixture").Start(context.Background(), adcFixtureSpan)
	span.End()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.ErrorContains(t, shutdown(ctx), "final export failed")
	require.Zero(t, sink.exchanges.Load())
	require.Zero(t, plaintextRequests.Load())
}

func TestADCTokenExchangePreservesShorterClientTimeout(t *testing.T) {
	issuerCanceled := make(chan struct{}, 1)
	releaseIssuer := make(chan struct{})
	sink := newADCFixture(t, "http/protobuf", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "could not read token request", http.StatusBadRequest)
			return
		}
		select {
		case <-r.Context().Done():
			select {
			case issuerCanceled <- struct{}{}:
			default:
			}
		case <-releaseIssuer:
		}
	})
	t.Cleanup(func() { close(releaseIssuer) })
	tokenClient := *sink.server.Client()
	tokenClient.Timeout = 200 * time.Millisecond
	setupCtx := context.WithValue(context.Background(), oauth2.HTTPClient, &tokenClient)
	registry := prometheus.NewRegistry()
	registry.MustRegister(prometheus.NewGauge(prometheus.GaugeOpts{Name: adcFixtureMetric, Help: "Local ADC fixture gauge."}))
	shutdown, err := Setup(setupCtx, configtypes.OpenTelemetry{
		Enabled: true, Metrics: true, GoogleCloudADCAuth: true,
	}, "adc-node", registry)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- shutdown(ctx) }()
	select {
	case <-issuerCanceled:
		require.NoError(t, ctx.Err(), "the token request should time out before the shutdown deadline")
	case <-ctx.Done():
		t.Error("the stalled token request lasted until the shutdown deadline")
	}
	// The metric exporter can retry a failed exchange. Stop those retries
	// after observing the first request end within the caller's timeout.
	cancel()
	require.Error(t, <-shutdownDone)
	require.Empty(t, sink.metrics)
}

type adcFixture struct {
	server    *httptest.Server
	exchanges atomic.Int64
	metrics   chan *metricspb.ExportMetricsServiceRequest
	traces    chan *tracepb.ExportTraceServiceRequest
}

func newADCFixture(t *testing.T, protocol string, tokenHandler http.HandlerFunc) *adcFixture {
	t.Helper()
	// Isolate the fixture from any OTLP settings on the test runner.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "OTEL_") {
			t.Setenv(key, "")
		}
	}
	f := &adcFixture{
		metrics: make(chan *metricspb.ExportMetricsServiceRequest, 4),
		traces:  make(chan *tracepb.ExportTraceServiceRequest, 1),
	}
	mux := http.NewServeMux()
	if tokenHandler == nil {
		tokenHandler = f.issueToken
	}
	mux.HandleFunc("POST /token", tokenHandler)
	if protocol == "grpc" {
		server := grpc.NewServer(grpc.UnaryInterceptor(f.receiveGRPC))
		metricspb.RegisterMetricsServiceServer(server, metricspb.UnimplementedMetricsServiceServer{})
		tracepb.RegisterTraceServiceServer(server, tracepb.UnimplementedTraceServiceServer{})
		t.Cleanup(server.Stop)
		mux.Handle("/", server)
	} else {
		mux.HandleFunc("POST /v1/metrics", f.receiveHTTP)
		mux.HandleFunc("POST /v1/traces", f.receiveHTTP)
	}
	f.server = httptest.NewUnstartedServer(mux)
	f.server.EnableHTTP2 = protocol == "grpc"
	f.server.StartTLS()
	t.Cleanup(f.server.Close)

	dir := t.TempDir()
	certPath := filepath.Join(dir, "collector.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.server.Certificate().Raw})
	require.NoError(t, os.WriteFile(certPath, cert, 0600))
	credentialsPath := filepath.Join(dir, "adc.json")
	credentials, err := json.Marshal(map[string]string{
		"type":          "authorized_user",
		"client_id":     "local-development-client",
		"client_secret": "local-development-client-secret",
		"refresh_token": adcFixtureRefresh,
		"token_uri":     f.server.URL + "/token",
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(credentialsPath, credentials, 0600))
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", credentialsPath)
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	if protocol == "grpc" {
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", f.server.URL)
		t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", certPath)
	} else {
		t.Setenv("OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", protocol)
		t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", f.server.URL+"/v1/metrics")
		t.Setenv("OTEL_EXPORTER_OTLP_METRICS_CERTIFICATE", certPath)
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", protocol)
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", f.server.URL+"/v1/traces")
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_CERTIFICATE", certPath)
	}
	t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "60000")
	t.Setenv("OTEL_BSP_SCHEDULE_DELAY", "60000")
	return f
}

func (f *adcFixture) issueToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != adcFixtureRefresh {
		http.Error(w, "unexpected token request", http.StatusBadRequest)
		return
	}
	f.exchanges.Add(1)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"access_token": adcFixtureToken,
		"token_type":   "Bearer",
	})
}

func (f *adcFixture) receiveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || r.Header.Get("Authorization") != "Bearer "+adcFixtureToken {
		http.Error(w, "expected ADC authorization over TLS", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "could not read export request", http.StatusBadRequest)
		return
	}
	switch r.URL.Path {
	case "/v1/metrics":
		msg := new(metricspb.ExportMetricsServiceRequest)
		if err = proto.Unmarshal(body, msg); err == nil {
			select {
			case f.metrics <- msg:
			default:
			}
		}
	case "/v1/traces":
		msg := new(tracepb.ExportTraceServiceRequest)
		if err = proto.Unmarshal(body, msg); err == nil {
			select {
			case f.traces <- msg:
			default:
			}
		}
	}
	if err != nil {
		http.Error(w, "invalid protobuf", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
}

func (f *adcFixture) receiveGRPC(ctx context.Context, req any, _ *grpc.UnaryServerInfo, _ grpc.UnaryHandler) (any, error) {
	auth := metadata.ValueFromIncomingContext(ctx, "authorization")
	if len(auth) != 1 || auth[0] != "Bearer "+adcFixtureToken {
		return nil, status.Error(codes.Unauthenticated, "expected ADC authorization")
	}
	switch msg := req.(type) {
	case *metricspb.ExportMetricsServiceRequest:
		select {
		case f.metrics <- msg:
		default:
		}
		return &metricspb.ExportMetricsServiceResponse{}, nil
	case *tracepb.ExportTraceServiceRequest:
		select {
		case f.traces <- msg:
		default:
		}
		return &tracepb.ExportTraceServiceResponse{}, nil
	default:
		return nil, status.Error(codes.Unimplemented, "unexpected export request")
	}
}
