// Modified by the Cedrazeka authors, 2026. See NOTICE.

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/build"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	bridge "go.opentelemetry.io/contrib/bridges/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	oteltrace "go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// googleCloudAuthScope is the OAuth2 scope used when authenticating to Google
// Cloud's OTLP endpoint (telemetry.googleapis.com) with Application Default
// Credentials.
const googleCloudAuthScope = "https://www.googleapis.com/auth/cloud-platform"

// newResource builds the OTel resource attached to telemetry providers.
// instanceID (Centrifugo node ID) becomes the default service.instance.id —
// backends that require points of a time series to arrive in order (notably
// Google Cloud Managed Service for Prometheus) reject or collapse metrics when
// several instances report under the same identity, so every process must
// carry a distinct one. Optional detectors run first, so both Centrifugo
// defaults and environment values override what they detect.
// OTEL_RESOURCE_ATTRIBUTES / OTEL_SERVICE_NAME are merged with precedence over
// Centrifugo defaults; the SDK's WithResource merges environment attributes
// too, but with the opposite precedence (explicitly passed attributes win
// there), so the env override must happen here.
func newResource(ctx context.Context, instanceID string, detectors ...resource.Detector) (*resource.Resource, error) {
	serviceName := os.Getenv("OTEL_SERVICE_NAME")
	if serviceName == "" {
		serviceName = brand.Ident()
	}
	rs, err := resource.New(ctx,
		resource.WithSchemaURL(semconv.SchemaURL),
		resource.WithDetectors(detectors...),
		resource.WithAttributes(
			semconv.ServiceNameKey.String(serviceName),
			semconv.ServiceInstanceIDKey.String(instanceID),
			attribute.String("version", build.Version),
		),
		resource.WithFromEnv(),
	)
	if err != nil {
		// resource.New returns a usable partial resource together with the
		// error (malformed OTEL_RESOURCE_ATTRIBUTES, failed detector), but
		// exporting telemetry under a wrong or incomplete identity is worse
		// than failing startup: both causes are actionable, and orchestrator
		// restarts cover transient ones (e.g. metadata server not ready yet).
		return nil, fmt.Errorf("error building opentelemetry resource: %w", err)
	}
	return rs, nil
}

// Setup attaches both signals to a single detected resource. The reader belongs
// to this App's registry, even when the HTTP scrape endpoint is disabled.
func Setup(ctx context.Context, cfg configtypes.OpenTelemetry, instanceID string, registry prometheus.Gatherer) (func(context.Context) error, error) {
	detectors, err := resourceDetectors(cfg)
	if err != nil {
		return nil, err
	}
	rs, err := newResource(ctx, instanceID, detectors...)
	if err != nil {
		// Metadata responses and malformed resource attributes can contain
		// identifying values. Do not copy SDK errors into startup logs.
		return nil, errors.New("OpenTelemetry resource initialization failed: check configured cloud metadata and OTEL_RESOURCE_ATTRIBUTES")
	}
	if cfg.Metrics && registry == nil {
		return nil, errors.New("OpenTelemetry metrics require an application registry")
	}

	// ADC caches the context used to resolve credentials for later refreshes.
	// Keep refreshes alive after startup, but cancel them on shutdown/rollback.
	authCtx, stopAuth := context.WithCancel(context.WithoutCancel(ctx))
	stopStartup := context.AfterFunc(ctx, stopAuth)
	defer stopStartup()
	var tokenSource oauth2.TokenSource
	if cfg.GoogleCloudADCAuth {
		tokenSource, err = google.DefaultTokenSource(credentialHTTPContext(authCtx), googleCloudAuthScope)
		if err != nil {
			stopAuth()
			return nil, errors.New("could not resolve Google Cloud application default credentials for OpenTelemetry")
		}
	}
	traceExporter, err := newTraceExporter(ctx, tokenSource)
	if err != nil {
		stopAuth()
		return nil, err
	}

	var meter *sdkmetric.MeterProvider
	if cfg.Metrics {
		exporter, err := newMetricExporter(ctx, tokenSource)
		if err != nil {
			stopAuth()
			_ = traceExporter.Shutdown(ctx)
			return nil, err
		}
		producer := bridge.NewMetricProducer(bridge.WithGatherer(registry))
		opts := []sdkmetric.PeriodicReaderOption{sdkmetric.WithProducer(producer)}
		if cfg.GoogleCloudADCAuth {
			opts = append(opts, sdkmetric.WithMaxExportBatchSize(200))
		}
		meter = sdkmetric.NewMeterProvider(sdkmetric.WithResource(rs), sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter, opts...)))
	}
	tracer := trace.NewTracerProvider(trace.WithBatcher(traceExporter), trace.WithResource(rs))
	otel.SetTracerProvider(tracer)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}))
	otel.SetErrorHandler(sdkErrorHandler{})

	return func(ctx context.Context) error {
		stopDeadline := context.AfterFunc(ctx, stopAuth)
		defer stopDeadline()
		defer stopAuth()
		if otel.GetTracerProvider() == oteltrace.TracerProvider(tracer) {
			otel.SetTracerProvider(noop.NewTracerProvider())
			otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
		}
		// Give both signals the full shutdown budget even if one sink is stalled.
		var wg sync.WaitGroup
		var metricErr error
		if meter != nil {
			wg.Go(func() { metricErr = meter.Shutdown(ctx) })
		}
		traceErr := tracer.Shutdown(ctx)
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return err
		}
		if traceErr != nil || metricErr != nil {
			return errors.New("OpenTelemetry final export failed")
		}
		return nil
	}, nil
}

// Exporters may include the collector response body or an endpoint in an
// error. Keep those values out of the application's diagnostics.
type sdkErrorHandler struct{}

func (sdkErrorHandler) Handle(err error) {
	log.Error().Str("component", "opentelemetry").Str("error_type", fmt.Sprintf("%T", err)).Msg("OpenTelemetry SDK error")
}
