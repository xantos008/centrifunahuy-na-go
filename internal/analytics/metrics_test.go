// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestAnalyticsMetrics(t *testing.T) {
	tests := []struct {
		name   string
		mode   brand.Mode
		prefix string
		native bool
	}{
		{name: "default classic", mode: brand.ModeDefault, prefix: "cedrazeka"},
		{name: "default native", mode: brand.ModeDefault, prefix: "cedrazeka", native: true},
		{name: "compatibility classic", mode: brand.ModeCentrifugo, prefix: "centrifugo"},
		{name: "compatibility native", mode: brand.ModeCentrifugo, prefix: "centrifugo", native: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			previous := brand.Current()
			brand.Set(tt.mode)
			t.Cleanup(func() { brand.Set(previous) })

			reg := prometheus.NewPedanticRegistry()
			m, err := NewMetrics(reg, tt.native)
			require.NoError(t, err)
			const kind = configtypes.AnalyticsPublications

			m.drop(kind, 2)
			m.drop(kind, 7)
			m.flush(kind, 10, 1, 125*time.Millisecond, true)
			m.flush(kind, 20, 2, 250*time.Millisecond, true)
			m.flush(kind, 20, 2, 500*time.Millisecond, false)

			m.drop("private-user-id", 1)
			m.flush("private-channel-id", 50, 1, time.Second, true)
			m.flush(kind, 50, 100, time.Second, true)

			gathered, err := reg.Gather()
			require.NoError(t, err)
			families := make(map[string]*dto.MetricFamily, len(gathered))
			for _, family := range gathered {
				families[family.GetName()] = family
			}
			prefix := tt.prefix + "_clickhouse_analytics_"
			dropped := families[prefix+"drop_count"]
			require.NotNil(t, dropped)
			require.Equal(t, dto.MetricType_COUNTER, dropped.GetType())
			require.Len(t, dropped.Metric, 1)
			require.Equal(t, map[string]string{"type": kind}, analyticsMetricLabels(dropped.Metric[0]))
			require.Equal(t, 9.0, dropped.Metric[0].GetCounter().GetValue())

			batchSize := families[prefix+"batch_size_histogram"]
			require.NotNil(t, batchSize)
			require.Equal(t, dto.MetricType_HISTOGRAM, batchSize.GetType())
			require.Len(t, batchSize.Metric, 1)
			require.Equal(t, map[string]string{"type": kind}, analyticsMetricLabels(batchSize.Metric[0]))
			checkAnalyticsHistogram(t, batchSize.Metric[0].GetHistogram(), tt.native, 3, 50)

			wantDurations := map[string]float64{"": .5, "1": .125, "2": .25}
			durations := families[prefix+"flush_duration_seconds_histogram"]
			require.NotNil(t, durations)
			require.Equal(t, dto.MetricType_HISTOGRAM, durations.GetType())
			require.Len(t, durations.Metric, 3)
			for _, metric := range durations.Metric {
				labels := analyticsMetricLabels(metric)
				require.Len(t, labels, 3)
				require.Equal(t, kind, labels["type"])
				retries, present := labels["retries"]
				require.True(t, present)
				require.Contains(t, wantDurations, retries)
				if retries == "" {
					require.Equal(t, "error", labels["result"])
				} else {
					require.Equal(t, "ok", labels["result"])
				}
				checkAnalyticsHistogram(t, metric.GetHistogram(), tt.native, 1, wantDurations[retries])
			}

			if tt.native {
				require.Len(t, families, 3)
				return
			}
			require.Len(t, families, 5)
			batchSummary := families[prefix+"batch_size"]
			require.NotNil(t, batchSummary)
			require.Equal(t, dto.MetricType_SUMMARY, batchSummary.GetType())
			require.Contains(t, batchSummary.GetHelp(), batchSize.GetName())
			require.Len(t, batchSummary.Metric, 1)
			require.Equal(t, map[string]string{"type": kind}, analyticsMetricLabels(batchSummary.Metric[0]))
			require.Equal(t, uint64(3), batchSummary.Metric[0].GetSummary().GetSampleCount())
			require.Equal(t, 50.0, batchSummary.Metric[0].GetSummary().GetSampleSum())

			flushSummary := families[prefix+"flush_duration_seconds"]
			require.NotNil(t, flushSummary)
			require.Equal(t, dto.MetricType_SUMMARY, flushSummary.GetType())
			require.Contains(t, flushSummary.GetHelp(), durations.GetName())
			require.Len(t, flushSummary.Metric, 3)
			for i, metric := range flushSummary.Metric {
				require.Equal(t, analyticsMetricLabels(durations.Metric[i]), analyticsMetricLabels(metric))
				require.Equal(t, durations.Metric[i].GetHistogram().GetSampleSum(), metric.GetSummary().GetSampleSum())
				require.Equal(t, uint64(1), metric.GetSummary().GetSampleCount())
			}
		})
	}
}

func TestAnalyticsMetricsRegistrationConflict(t *testing.T) {
	reg := prometheus.NewPedanticRegistry()
	dropped := prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: brand.Ident(),
		Subsystem: "clickhouse_analytics",
		Name:      "drop_count",
		Help:      "Conflicting metric.",
	})
	require.NoError(t, reg.Register(dropped))
	_, err := NewMetrics(reg, false)
	require.Error(t, err)

	require.True(t, reg.Unregister(dropped))
	// Prometheus remembers a registered family's descriptor after unregistering
	// it. Check an unrelated metric from the failed group for partial registration.
	require.NoError(t, reg.Register(prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: brand.Ident(),
		Subsystem: "clickhouse_analytics",
		Name:      "batch_size",
		Help:      "A new metric.",
	})))
}

func analyticsMetricLabels(metric *dto.Metric) map[string]string {
	labels := make(map[string]string, len(metric.Label))
	for _, label := range metric.Label {
		labels[label.GetName()] = label.GetValue()
	}
	return labels
}

func checkAnalyticsHistogram(t *testing.T, histogram *dto.Histogram, native bool, count uint64, sum float64) {
	t.Helper()
	require.NotNil(t, histogram)
	require.Equal(t, count, histogram.GetSampleCount())
	require.Equal(t, sum, histogram.GetSampleSum())
	if native {
		require.NotNil(t, histogram.Schema)
		require.NotEmpty(t, histogram.PositiveSpan)
		require.Empty(t, histogram.Bucket)
	} else {
		require.Nil(t, histogram.Schema)
		require.NotEmpty(t, histogram.Bucket)
	}
}
