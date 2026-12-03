# OpenTelemetry metrics export

Set `opentelemetry.enabled` and `opentelemetry.metrics` to `true` to export the node's Prometheus registry over OTLP. The export works with the Prometheus HTTP endpoint disabled. Set `prometheus.enabled` to `true` if you also want a scraper to pull from `/metrics`. Both consumers read the same in-process instrumentation. Setting `opentelemetry.metrics` to `false` disables the metrics export while preserving the enabled tracing pipeline. Restart the node after changing these settings. [OpenTelemetry metrics contract](https://centrifugal.dev/docs/pro/observability_enhancements#opentelemetry-metrics-export)

```json
{
  "opentelemetry": {
    "enabled": true,
    "metrics": true
  }
}
```

Set the endpoint in the server environment. For an OTLP/HTTP collector on the same host, use `OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318`. The default protocol is `http/protobuf`, which appends `/v1/metrics` and `/v1/traces` to the shared endpoint. For gRPC, set `OTEL_EXPORTER_OTLP_PROTOCOL=grpc` and point the endpoint to the collector's gRPC receiver, commonly port 4317. Use an `https://` endpoint for TLS. The standard signal-specific `OTEL_EXPORTER_OTLP_METRICS_*` and `OTEL_EXPORTER_OTLP_TRACES_*` settings can override the shared endpoint, protocol, headers, certificate, and export timeout. A signal-specific HTTP endpoint is the complete URL, including its signal path. Set `OTEL_METRIC_EXPORT_INTERVAL` and `OTEL_METRIC_EXPORT_TIMEOUT` in milliseconds to tune the metrics reader. [OTLP exporter settings](https://opentelemetry.io/docs/specs/otel/protocol/exporter/#configuration-options) · [SDK metric reader settings](https://opentelemetry.io/docs/specs/otel/configuration/sdk-environment-variables/#periodic-exporting-metricreader)

## Metric types

Prometheus gauge values become OTLP gauges and counters become cumulative monotonic sums. Classic histograms export with explicit bucket boundaries. Set `prometheus.native_histograms` to `true` for supported instruments to export exponential histograms. When scraping native histograms, use Prometheus's protobuf scrape format for the full bucket data. [OpenTelemetry Prometheus bridge](https://pkg.go.dev/go.opentelemetry.io/contrib/bridges/prometheus@v0.72.0) · [Native histogram contract](https://centrifugal.dev/docs/pro/observability_enhancements#pair-with-native-histograms-for-full-fidelity)

With native histograms disabled, existing Summary instruments appear as OTLP Summary data points and remain available on the scrape endpoint when it is enabled. Some OTLP backends discard Summary data. Use the corresponding `_histogram` families for dashboards and alerts. Enabling native histograms retires the deprecated Cedrazeka Summary instruments. [Summary migration](https://centrifugal.dev/docs/pro/observability_enhancements#summary-instruments-are-deprecated)

## Resource identity

Metrics and traces share resource attributes. The default `service.name` is `cedrazeka`, or `centrifugo` in compatibility mode. The default `service.instance.id` is the current node ID. Set `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES` to override defaults and add attributes. Keep any explicit `service.instance.id` distinct per running node to avoid combining or interleaving their time series. [Compatibility naming](compat-mode.md) · [Google Cloud metric identity](https://docs.cloud.google.com/stackdriver/docs/reference/telemetry/v1.metrics)

The optional `opentelemetry.resource_detectors` list accepts `gcp` and `aws`. At startup, selected detectors add cloud metadata from the platform, such as project or account, region, and instance identity. Off-platform detectors leave the resource intact. If a selected platform is detected but its required metadata is unavailable, the node fails startup. When metadata is completely blocked, the server can identify the platform only from independent signals such as ECS environment variables or EC2 host information. Configured resource attributes take precedence over detected values. [Cloud resource detector contract](https://centrifugal.dev/docs/pro/observability_enhancements#cloud-resource-detectors)

## Google Cloud

With `opentelemetry.google_cloud_adc_auth` enabled, both metrics and traces use Google Cloud Application Default Credentials. The exporters obtain and refresh a bearer token through ADC. Use an `https://` endpoint for HTTP/protobuf or TLS for gRPC and leave any applicable OTLP insecure settings disabled. The metrics exporter batches each registry snapshot into requests of up to 200 data points to meet the Google Cloud Telemetry API limit. For a direct export, point `OTEL_EXPORTER_OTLP_ENDPOINT` at `https://telemetry.googleapis.com`, set `OTEL_EXPORTER_OTLP_PROTOCOL=grpc` and provide `OTEL_RESOURCE_ATTRIBUTES=gcp.project_id=PROJECT_ID`. You can enable the `gcp` detector to populate available platform attributes. Enable the required Google Cloud APIs and grant the exporting identity access to the project. [Google Cloud authentication](https://docs.cloud.google.com/stackdriver/docs/reference/telemetry/authentication) · [Google Cloud metrics SDK setup](https://docs.cloud.google.com/stackdriver/docs/otlp-metrics/use-sdks) · [ADC configuration contract](https://centrifugal.dev/docs/pro/observability_enhancements#export-to-google-cloud-adc)

## Collector failures

During an outage, check the server's OpenTelemetry error logs and the receiver's endpoint, protocol, and authentication settings. Export retries run within export deadlines. ADC token exchange HTTP requests have a 10-second timeout. Collection resumes on following intervals after the receiver recovers. The node collects a fresh snapshot each interval and does not store failed snapshots for later replay. During graceful shutdown, the exporters attempt a final flush within the server's shutdown budget. [OTLP retry behavior](https://opentelemetry.io/docs/specs/otel/protocol/exporter/#retry)
