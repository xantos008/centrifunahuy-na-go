// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cristalhq/jwt/v5"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	collector "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	tracecollector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

type mountedOTLPCollector struct {
	collector.UnimplementedMetricsServiceServer
	requests chan *collector.ExportMetricsServiceRequest
}

func (c *mountedOTLPCollector) Export(_ context.Context, req *collector.ExportMetricsServiceRequest) (*collector.ExportMetricsServiceResponse, error) {
	select {
	case c.requests <- req:
	default:
	}
	return &collector.ExportMetricsServiceResponse{}, nil
}

func (c *mountedOTLPCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	req := &collector.ExportMetricsServiceRequest{}
	if !decodeMountedOTLP(w, r, "/v1/metrics", req) {
		return
	}
	_, _ = c.Export(r.Context(), req)
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
}

func decodeMountedOTLP(w http.ResponseWriter, r *http.Request, path string, req proto.Message) bool {
	if r.Method != http.MethodPost || r.URL.Path != path || r.Header.Get("Content-Type") != "application/x-protobuf" {
		http.Error(w, "unexpected OTLP request", http.StatusBadRequest)
		return false
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "reading OTLP request", http.StatusBadRequest)
		return false
	}
	if err := proto.Unmarshal(body, req); err != nil {
		http.Error(w, "decoding OTLP request", http.StatusBadRequest)
		return false
	}
	return true
}

func mountedOTLPEnv(t *testing.T, protocol, endpoint string) {
	t.Helper()
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if strings.HasPrefix(key, "OTEL_") {
			t.Setenv(key, "")
		}
	}
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", protocol)
	t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "50")
	t.Setenv("OTEL_METRIC_EXPORT_TIMEOUT", "1000")
	t.Setenv("OTEL_BSP_SCHEDULE_DELAY", "50")
}

func startMountedOTLPCollector(t *testing.T, protocol string) *mountedOTLPCollector {
	t.Helper()
	c := &mountedOTLPCollector{requests: make(chan *collector.ExportMetricsServiceRequest, 32)}
	if protocol == "grpc" {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		server := grpc.NewServer()
		t.Cleanup(server.Stop)
		collector.RegisterMetricsServiceServer(server, c)
		go func() { _ = server.Serve(listener) }()
		mountedOTLPEnv(t, protocol, "http://"+listener.Addr().String())
	} else {
		server := httptest.NewServer(c)
		t.Cleanup(server.Close)
		mountedOTLPEnv(t, protocol, server.URL)
	}
	return c
}

func newMountedOTLPApp(t *testing.T, enableOTel, enableMetrics, scrape, native bool, extras ...Extension) *App {
	t.Helper()
	t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "0")
	cfg := fmt.Sprintf(`{
		"http_server":{"address":"127.0.0.1"},
		"client":{"token":{"hmac_secret_key":%q}},
		"channel":{"without_namespace":{"allow_subscribe_for_client":true}},
		"http_api":{"key":"api-key"},
		"prometheus":{"enabled":%t,"native_histograms":%t,"client_labels":["region"]},
		"opentelemetry":{"enabled":%t,"metrics":%t,"api":true},
		"shutdown":{"timeout":"1s"},
		"usage_stats":{"disabled":true}
	}`, clientLabelMetricTestHMACKey, scrape, native, enableOTel, enableMetrics)
	opts := Options{Extensions: extras}
	a, err := New(Centrifugo(opts), writeConfig(t, cfg), opts)
	require.NoError(t, err)
	t.Cleanup(a.Close)
	require.NoError(t, a.Start())
	return a
}

func waitMountedOTLP(t *testing.T, c *mountedOTLPCollector, ready func(map[string]*metricspb.Metric) bool) (*collector.ExportMetricsServiceRequest, map[string]*metricspb.Metric) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case req := <-c.requests:
			families := make(map[string]*metricspb.Metric)
			for _, resource := range req.GetResourceMetrics() {
				for _, scope := range resource.GetScopeMetrics() {
					for _, metric := range scope.GetMetrics() {
						families[metric.GetName()] = metric
					}
				}
			}
			if ready(families) {
				return req, families
			}
		case <-timer.C:
			t.Fatal("collector did not receive expected metrics")
		}
	}
}

func mountedOTLPAttrs(attrs []*commonpb.KeyValue) map[string]string {
	result := make(map[string]string, len(attrs))
	for _, attr := range attrs {
		result[attr.GetKey()] = attr.GetValue().GetStringValue()
	}
	return result
}

func mountedOTLPTotal(points []*metricspb.NumberDataPoint) float64 {
	var total float64
	for _, point := range points {
		if v, ok := point.GetValue().(*metricspb.NumberDataPoint_AsInt); ok {
			total += float64(v.AsInt)
		} else {
			total += point.GetAsDouble()
		}
	}
	return total
}

func TestMountedOTLPMetrics(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, ident string
		mode                  brand.Mode
		scrape, native        bool
	}{
		{"cedrazeka_classic_http", "http/protobuf", "cedrazeka", brand.ModeDefault, true, false},
		{"centrifugo_native_grpc", "grpc", "centrifugo", brand.ModeCentrifugo, true, true},
		{"cedrazeka_scrape_disabled", "http/protobuf", "cedrazeka", brand.ModeDefault, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldMode := brand.Current()
			brand.Set(tc.mode)
			t.Cleanup(func() { brand.Set(oldMode) })

			c := startMountedOTLPCollector(t, tc.protocol)
			a := newMountedOTLPApp(t, true, true, tc.scrape, tc.native)
			connectOTLPMetricsClients(t, a, c, tc.ident, tc.scrape, tc.native)
		})
	}
}

func TestMountedOTLPMetricsResourceOverrides(t *testing.T) {
	c := startMountedOTLPCollector(t, "grpc")
	endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	traces := make(chan *tracecollector.ExportTraceServiceRequest, 1)
	traceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := &tracecollector.ExportTraceServiceRequest{}
		if !decodeMountedOTLP(w, r, "/v1/traces", req) {
			return
		}
		select {
		case traces <- req:
		default:
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(traceServer.Close)
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", endpoint)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", traceServer.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "grpc")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "service.name=lower-priority-name,service.instance.id=fixture-instance,deployment.environment.name=fixture")
	t.Setenv("OTEL_SERVICE_NAME", "fixture-service")
	a := newMountedOTLPApp(t, true, true, false, false)
	namespaceMetricAPI(t, a, "info", "{}")
	req, _ := waitMountedOTLP(t, c, func(metrics map[string]*metricspb.Metric) bool {
		return metrics["process_start_time_seconds"] != nil
	})
	require.Len(t, req.GetResourceMetrics(), 1)
	attrs := mountedOTLPAttrs(req.GetResourceMetrics()[0].GetResource().GetAttributes())
	require.Equal(t, "fixture-service", attrs["service.name"])
	require.Equal(t, "fixture-instance", attrs["service.instance.id"])
	require.Equal(t, "fixture", attrs["deployment.environment.name"])
	select {
	case trace := <-traces:
		require.Len(t, trace.GetResourceSpans(), 1)
		resourceSpans := trace.GetResourceSpans()[0]
		require.NotEmpty(t, resourceSpans.GetScopeSpans())
		require.NotEmpty(t, resourceSpans.GetScopeSpans()[0].GetSpans())
		require.Equal(t, attrs, mountedOTLPAttrs(resourceSpans.GetResource().GetAttributes()))
	case <-time.After(5 * time.Second):
		t.Fatal("collector did not receive the API trace")
	}
}

func connectOTLPMetricsClients(t *testing.T, a *App, c *mountedOTLPCollector, ident string, scrape, native bool) {
	t.Helper()
	const clients = 18
	const private = "fixture-private-"
	signer, err := jwt.NewSignerHS(jwt.HS256, []byte(clientLabelMetricTestHMACKey))
	require.NoError(t, err)
	connections := make([]*websocket.Conn, 0, clients)
	tokens := make([]string, 0, clients)
	for i := range clients {
		token, err := jwt.NewBuilder(signer).Build(struct {
			Subject string            `json:"sub"`
			Labels  map[string]string `json:"labels"`
		}{
			Subject: fmt.Sprintf("%suser-%d", private, i),
			Labels:  map[string]string{"region": fmt.Sprintf("region-%d", i), "token": private + "token", "session_id": private + "session"},
		})
		require.NoError(t, err)
		rawToken := token.String()
		ws := dialMetricTestClient(t, a)
		connections = append(connections, ws)
		tokens = append(tokens, rawToken)
		connect := fmt.Sprintf(`{"id":1,"connect":{"name":"js","version":%q,"token":%q}}`, private+"version", rawToken)
		require.NotNil(t, metricTestCommand(t, ws, connect).GetConnect())
		subscribe := fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, fmt.Sprintf("%schannel-%d", private, i))
		require.NotNil(t, metricTestCommand(t, ws, subscribe).GetSubscribe())
	}

	counterName := ident + "_client_connections_accepted"
	gaugeName := ident + "_client_connections_inflight"
	histogramName := ident + "_client_command_duration_seconds_histogram"
	summaryName := ident + "_client_command_duration_seconds"
	req, families := waitMountedOTLP(t, c, func(metrics map[string]*metricspb.Metric) bool {
		return mountedOTLPTotal(metrics[counterName].GetSum().GetDataPoints()) == clients &&
			mountedOTLPTotal(metrics[gaugeName].GetGauge().GetDataPoints()) == clients
	})
	require.Len(t, req.GetResourceMetrics(), 1)
	resource := mountedOTLPAttrs(req.GetResourceMetrics()[0].GetResource().GetAttributes())
	require.Equal(t, a.node.ID(), resource["service.instance.id"])
	require.Equal(t, ident, resource["service.name"])

	sum := families[counterName].GetSum()
	require.True(t, sum.GetIsMonotonic())
	require.Equal(t, metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE, sum.GetAggregationTemporality())
	for _, points := range [][]*metricspb.NumberDataPoint{sum.GetDataPoints(), families[gaugeName].GetGauge().GetDataPoints()} {
		require.Len(t, points, 17)
		seen := map[string]float64{}
		for _, point := range points {
			labels := mountedOTLPAttrs(point.GetAttributes())
			region := labels["app_region"]
			delete(labels, "app_region")
			require.Equal(t, map[string]string{"transport": "websocket", "accept_protocol": "", "client_name": "js", "client_version": "unregistered"}, labels)
			require.NotEmpty(t, region)
			require.NotContains(t, seen, region)
			seen[region] = mountedOTLPTotal([]*metricspb.NumberDataPoint{point})
		}
		require.EqualValues(t, 2, seen["other"])
		for i := range 16 {
			require.EqualValues(t, 1, seen[fmt.Sprintf("region-%d", i)])
		}
	}

	if native {
		histogram := families[histogramName].GetExponentialHistogram()
		require.NotEmpty(t, histogram.GetDataPoints())
		require.Equal(t, metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE, histogram.GetAggregationTemporality())
		var count uint64
		for _, point := range histogram.GetDataPoints() {
			count += point.GetCount()
			bucketTotal := point.GetZeroCount()
			for _, bucket := range point.GetPositive().GetBucketCounts() {
				bucketTotal += bucket
			}
			require.Equal(t, point.GetCount(), bucketTotal)
		}
		require.GreaterOrEqual(t, count, uint64(clients))
		require.NotContains(t, families, summaryName)
	} else {
		histogram := families[histogramName].GetHistogram()
		require.NotEmpty(t, histogram.GetDataPoints())
		require.Equal(t, metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE, histogram.GetAggregationTemporality())
		var count uint64
		for _, point := range histogram.GetDataPoints() {
			count += point.GetCount()
			require.NotEmpty(t, point.GetExplicitBounds())
			require.Len(t, point.GetBucketCounts(), len(point.GetExplicitBounds())+1)
			var bucketTotal uint64
			for _, bucket := range point.GetBucketCounts() {
				bucketTotal += bucket
			}
			require.Equal(t, point.GetCount(), bucketTotal)
		}
		require.GreaterOrEqual(t, count, uint64(clients))
		summary := families[summaryName].GetSummary()
		require.NotEmpty(t, summary.GetDataPoints())
		var summaryCount uint64
		for _, point := range summary.GetDataPoints() {
			summaryCount += point.GetCount()
		}
		require.GreaterOrEqual(t, summaryCount, uint64(clients))
		require.Contains(t, families[summaryName].GetDescription(), "DEPRECATED")
	}

	data, err := proto.Marshal(req)
	require.NoError(t, err)
	payload := string(data)
	require.False(t, strings.Contains(payload, private), "private fixture attribute exported")
	require.False(t, strings.Contains(payload, clientLabelMetricTestHMACKey), "test HMAC key exported")
	for _, token := range tokens {
		require.False(t, strings.Contains(payload, token), "test connect token exported")
	}

	if scrape {
		families := scrapePrometheusMetrics(t, a)
		require.Len(t, families[counterName].GetMetric(), 17)
		require.Len(t, families[gaugeName].GetMetric(), 17)
		if native {
			require.NotContains(t, families, summaryName)
		} else {
			require.Equal(t, dto.MetricType_SUMMARY, families[summaryName].GetType())
			require.Contains(t, families[summaryName].GetHelp(), "DEPRECATED")
			require.NotEmpty(t, families[summaryName].GetMetric())
		}
		require.NotEmpty(t, families[histogramName].GetMetric())
		for _, family := range families {
			for _, point := range family.GetMetric() {
				for _, label := range point.GetLabel() {
					require.False(t, strings.Contains(label.GetValue(), private), "private fixture attribute scraped in %s", family.GetName())
				}
			}
		}
	} else {
		requireMountedMetricsStatus(t, a, http.StatusNotFound)
	}

	for _, ws := range connections {
		require.NoError(t, ws.Close())
	}
	_, families = waitMountedOTLP(t, c, func(metrics map[string]*metricspb.Metric) bool {
		gauge := metrics[gaugeName].GetGauge()
		return len(gauge.GetDataPoints()) == 17 && mountedOTLPTotal(gauge.GetDataPoints()) == 0
	})
	require.EqualValues(t, clients, mountedOTLPTotal(families[counterName].GetSum().GetDataPoints()))
	for _, point := range families[gaugeName].GetGauge().GetDataPoints() {
		require.Zero(t, mountedOTLPTotal([]*metricspb.NumberDataPoint{point}))
	}
}

func requireMountedMetricsStatus(t *testing.T, a *App, want int) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + httpAddr(t, a) + "/metrics")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, want, resp.StatusCode)
}

func TestMountedOTLPMetricsDisabled(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		enableOTel, enableMetrics bool
	}{
		{"master_disabled", false, true},
		{"metrics_disabled", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := startMountedOTLPCollector(t, "http/protobuf")
			a := newMountedOTLPApp(t, tc.enableOTel, tc.enableMetrics, true, false)
			requireMountedMetricsStatus(t, a, http.StatusOK)
			// Allow several periodic collection intervals, including shutdown, to
			// expose any mistakenly started metrics provider.
			select {
			case <-c.requests:
				t.Fatal("collector received disabled metrics")
			case <-time.After(200 * time.Millisecond):
			}
			a.Close()
			select {
			case <-c.requests:
				t.Fatal("collector received disabled metrics during shutdown")
			default:
			}
		})
	}
}

func TestMountedOTLPMetricsCollectorRecovery(t *testing.T) {
	c := &mountedOTLPCollector{requests: make(chan *collector.ExportMetricsServiceRequest, 32)}
	var available atomic.Bool
	var stalled atomic.Bool
	rejected := make(chan struct{}, 1)
	blocked := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if stalled.Load() {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case blocked <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		if !available.Load() {
			select {
			case rejected <- struct{}{}:
			default:
			}
			http.Error(w, "fixture-private-collector-response", http.StatusInternalServerError)
			return
		}
		c.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	mountedOTLPEnv(t, "http/protobuf", server.URL)
	t.Setenv("OTEL_METRIC_EXPORT_TIMEOUT", "10000")
	logs := &logRecorder{}
	a := newMountedOTLPApp(t, true, true, false, false, logs)
	select {
	case <-rejected:
	case <-time.After(5 * time.Second):
		t.Fatal("collector did not receive a periodic export")
	}

	// Traffic still succeeds while the collector rejects exports.
	connectClientLabelMetricClient(t, a, "fixture-private-user", "fixture-private-channel", map[string]string{"token": "fixture-private-token"})
	available.Store(true)
	name := brand.Ident() + "_client_connections_accepted"
	waitMountedOTLP(t, c, func(metrics map[string]*metricspb.Metric) bool {
		return mountedOTLPTotal(metrics[name].GetSum().GetDataPoints()) == 1
	})

	stalled.Store(true)
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("collector did not receive a stalled export")
	}
	done := make(chan struct{})
	go func() {
		a.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown exceeded its timeout while collector was stalled")
	}
	require.Contains(t, logs.String(), "OpenTelemetry SDK error")
	require.NotContains(t, logs.String(), "fixture-private-")
	require.NotContains(t, logs.String(), clientLabelMetricTestHMACKey)
}
