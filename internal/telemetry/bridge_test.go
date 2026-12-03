// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package telemetry

import (
	"fmt"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	bridge "go.opentelemetry.io/contrib/bridges/prometheus"
	"go.opentelemetry.io/otel"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestFailedMetricsSetupLeavesTracerInPlace(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://127.0.0.1:1/v1/traces")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "invalid")
	previous := otel.GetTracerProvider()
	stop, err := Setup(t.Context(), configtypes.OpenTelemetry{Enabled: true, Metrics: true}, "test-node", prometheus.NewRegistry())
	require.ErrorContains(t, err, "metrics protocol")
	require.Nil(t, stop)
	require.Equal(t, previous, otel.GetTracerProvider())
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "private-fixture-value")
	_, err = Setup(t.Context(), configtypes.OpenTelemetry{}, "test-node", nil)
	require.ErrorContains(t, err, "OTEL_RESOURCE_ATTRIBUTES")
	require.NotContains(t, err.Error(), "private-fixture-value")
}

func BenchmarkRegistrySnapshot(b *testing.B) {
	reg := prometheus.NewRegistry()
	counter := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "operations_total", Help: "Operations."}, []string{"tier"})
	reg.MustRegister(counter)
	for i := range 64 {
		counter.WithLabelValues(fmt.Sprint(i)).Inc()
	}
	b.Run("gather", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := reg.Gather(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("gather_and_convert", func(b *testing.B) {
		producer := bridge.NewMetricProducer(bridge.WithGatherer(reg))
		b.ReportAllocs()
		for b.Loop() {
			if _, err := producer.Produce(b.Context()); err != nil {
				b.Fatal(err)
			}
		}
	})
}
