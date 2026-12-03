// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/oauth"
)

// TokenSource.Token has no request context. Bound the HTTP token exchange
// itself so an unresponsive issuer cannot stall subsequent collection cycles.
func credentialHTTPContext(ctx context.Context) context.Context {
	client, _ := ctx.Value(oauth2.HTTPClient).(*http.Client)
	if client == nil {
		client = http.DefaultClient
	}
	bounded := *client
	if bounded.Timeout == 0 || bounded.Timeout > 10*time.Second {
		bounded.Timeout = 10 * time.Second
	}
	return context.WithValue(ctx, oauth2.HTTPClient, &bounded)
}

func signalOption(signal, option string) string {
	if value := os.Getenv("OTEL_EXPORTER_OTLP_" + signal + "_" + option); value != "" {
		return value
	}
	return os.Getenv("OTEL_EXPORTER_OTLP_" + option)
}

func newTraceExporter(ctx context.Context, ts oauth2.TokenSource) (*otlptrace.Exporter, error) {
	switch signalOption("TRACES", "PROTOCOL") {
	case "", "http/protobuf":
		var opts []otlptracehttp.Option
		if ts != nil {
			client, err := adcHTTPClient("TRACES", ts)
			if err != nil {
				return nil, err
			}
			opts = append(opts, otlptracehttp.WithHTTPClient(client))
		}
		return otlptracehttp.New(ctx, opts...)
	case "grpc":
		var opts []otlptracegrpc.Option
		if ts != nil {
			opts = append(opts, otlptracegrpc.WithDialOption(grpc.WithPerRPCCredentials(oauth.TokenSource{TokenSource: ts})))
		}
		return otlptracegrpc.New(ctx, opts...)
	default:
		return nil, errors.New("unsupported OTLP traces protocol (use http/protobuf or grpc)")
	}
}

func newMetricExporter(ctx context.Context, ts oauth2.TokenSource) (sdkmetric.Exporter, error) {
	switch signalOption("METRICS", "PROTOCOL") {
	case "", "http/protobuf":
		var opts []otlpmetrichttp.Option
		if ts != nil {
			client, err := adcHTTPClient("METRICS", ts)
			if err != nil {
				return nil, err
			}
			opts = append(opts, otlpmetrichttp.WithHTTPClient(client))
		}
		return otlpmetrichttp.New(ctx, opts...)
	case "grpc":
		var opts []otlpmetricgrpc.Option
		if ts != nil {
			opts = append(opts, otlpmetricgrpc.WithDialOption(grpc.WithPerRPCCredentials(oauth.TokenSource{TokenSource: ts})))
		}
		return otlpmetricgrpc.New(ctx, opts...)
	default:
		return nil, errors.New("unsupported OTLP metrics protocol (use http/protobuf or grpc)")
	}
}

// Supplying WithHTTPClient transfers responsibility for the timeout and TLS
// options from the SDK to the application. Scope the OAuth transport to the
// collector, including redirects, and keep token exchange on its own client.
func adcHTTPClient(signal string, ts oauth2.TokenSource) (*http.Client, error) {
	if endpoint := signalOption(signal, "ENDPOINT"); endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, fmt.Errorf("OTLP %s HTTP export with ADC requires an HTTPS endpoint", signal)
		}
	}
	timeout := 10 * time.Second
	if value := signalOption(signal, "TIMEOUT"); value != "" {
		var err error
		timeout, err = time.ParseDuration(value + "ms")
		if err != nil || timeout <= 0 {
			return nil, fmt.Errorf("invalid OTLP %s HTTP timeout in milliseconds", signal)
		}
	}
	conf := configtypes.TLSConfig{
		ServerCAPem: configtypes.PEMData(signalOption(signal, "CERTIFICATE")),
		CertPem:     configtypes.PEMData(signalOption(signal, "CLIENT_CERTIFICATE")),
		KeyPem:      configtypes.PEMData(signalOption(signal, "CLIENT_KEY")),
	}
	if (conf.CertPem == "") != (conf.KeyPem == "") {
		return nil, fmt.Errorf("OTLP %s client certificate and key must be configured together", signal)
	}
	transport := http.DefaultTransport
	if conf.ServerCAPem != "" || conf.CertPem != "" || conf.KeyPem != "" {
		conf.Enabled = true
		tlsConfig, err := conf.ToGoTLSConfig("OpenTelemetry " + signal)
		if err != nil {
			return nil, fmt.Errorf("invalid OTLP %s HTTP TLS configuration", signal)
		}
		base, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, errors.New("cannot configure OTLP TLS on custom default HTTP transport")
		}
		tr := base.Clone()
		tr.TLSClientConfig = tlsConfig
		transport = tr
	}
	return &http.Client{
		Transport:     secureADCTransport{auth: &oauth2.Transport{Source: ts, Base: transport}},
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// The SDK also accepts an INSECURE environment override on an HTTPS URL.
// Check the final request before OAuth can mint or attach a bearer token.
type secureADCTransport struct {
	auth *oauth2.Transport
}

func (tr secureADCTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return nil, errors.New("OpenTelemetry ADC requires HTTPS")
	}
	return tr.auth.RoundTrip(req)
}
