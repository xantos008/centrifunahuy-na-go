// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"errors"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const analyticsSubsystem = "clickhouse_analytics"

// Metrics records the health of the ClickHouse analytics exporter.
type Metrics struct {
	dropped       *prometheus.CounterVec
	flushDuration analyticsDistribution
	batchSize     analyticsDistribution
}

// NewMetrics registers the exporter metrics with the application's registry.
func NewMetrics(reg prometheus.Registerer, nativeHistograms bool) (*Metrics, error) {
	if reg == nil {
		return nil, errors.New("analytics metrics require a registry")
	}

	namespace := brand.Ident()
	// Register as a group so a conflict cannot leave partially registered metrics.
	group := prometheus.NewRegistry()
	m := &Metrics{
		dropped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: analyticsSubsystem,
			Name:      "drop_count",
			Help:      "Number of analytics events discarded because a buffer was full or at shutdown.",
		}, []string{"type"}),
		flushDuration: newAnalyticsDistribution(group, namespace, "flush_duration_seconds",
			"Duration of a ClickHouse analytics flush, including any immediate retry.",
			[]string{"type", "retries", "result"}, prometheus.DefBuckets, nativeHistograms),
		batchSize: newAnalyticsDistribution(group, namespace, "batch_size",
			"Number of rows per ClickHouse analytics flush.",
			[]string{"type"}, []float64{1, 10, 100, 1_000, 10_000, 50_000, 100_000, 1_000_000}, nativeHistograms),
	}
	group.MustRegister(m.dropped)
	if err := reg.Register(group); err != nil {
		return nil, fmt.Errorf("register analytics metrics: %w", err)
	}
	return m, nil
}

func (m *Metrics) drop(kind string, n int) {
	if m == nil || n <= 0 {
		return
	}
	if _, known := (configtypes.AnalyticsExports{}).Options(kind); known {
		m.dropped.WithLabelValues(kind).Add(float64(n))
	}
}

// flush records one completed batch cycle, including its immediate retry.
func (m *Metrics) flush(kind string, size, attempts int, elapsed time.Duration, ok bool) {
	if m == nil || size <= 0 {
		return
	}
	if _, known := (configtypes.AnalyticsExports{}).Options(kind); !known {
		return
	}
	result, retries := "error", ""
	if ok {
		result = "ok"
		switch attempts {
		case 1:
			retries = "1"
		case 2:
			retries = "2"
		default:
			return
		}
	}
	m.flushDuration.observe(elapsed.Seconds(), kind, retries, result)
	m.batchSize.observe(float64(size), kind)
}

type analyticsDistribution struct {
	histogram *prometheus.HistogramVec
	summary   *prometheus.SummaryVec
}

func newAnalyticsDistribution(reg *prometheus.Registry, namespace, name, help string, labels []string, buckets []float64, native bool) analyticsDistribution {
	opts := prometheus.HistogramOpts{
		Namespace: namespace,
		Subsystem: analyticsSubsystem,
		Name:      name + "_histogram",
		Help:      help,
		Buckets:   buckets,
	}
	if native {
		opts.Buckets = nil
		opts.NativeHistogramBucketFactor = 1.1
		opts.NativeHistogramMaxBucketNumber = 200
		opts.NativeHistogramMinResetDuration = time.Hour
	}

	dist := analyticsDistribution{histogram: prometheus.NewHistogramVec(opts, labels)}
	reg.MustRegister(dist.histogram)
	if !native {
		dist.summary = prometheus.NewSummaryVec(prometheus.SummaryOpts{
			Namespace:  namespace,
			Subsystem:  analyticsSubsystem,
			Name:       name,
			Help:       "Deprecated. Use " + prometheus.BuildFQName(namespace, analyticsSubsystem, opts.Name) + ". " + help,
			Objectives: map[float64]float64{0.5: 0.05, 0.99: 0.001, 0.999: 0.0001},
		}, labels)
		reg.MustRegister(dist.summary)
	}
	return dist
}

func (d analyticsDistribution) observe(value float64, labels ...string) {
	d.histogram.WithLabelValues(labels...).Observe(value)
	if d.summary != nil {
		d.summary.WithLabelValues(labels...).Observe(value)
	}
}
