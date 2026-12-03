// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/client"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type publicationBenchmarkSink struct{ release <-chan struct{} }

func (s publicationBenchmarkSink) WriteBatch(ctx context.Context, _ []analytics.Row) error {
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func BenchmarkAnalyticsNodePublish(b *testing.B) {
	payload := []byte(`{"message":"benchmark publication"}`)
	const channel = "bench:publications"
	for _, tt := range []struct {
		name    string
		enabled bool
	}{
		{name: "disabled"},
		{name: "full", enabled: true},
	} {
		b.Run(tt.name, func(b *testing.B) {
			cfg := config.DefaultConfig()
			cfg.Channel.Namespaces = []configtypes.ChannelNamespace{{Name: "bench"}}
			container, err := config.NewContainer(cfg)
			require.NoError(b, err)
			cfg.ClickHouseAnalytics.Enabled = tt.enabled
			cfg.ClickHouseAnalytics.Export.Publications.AnalyticsExportOptions = configtypes.AnalyticsExportOptions{
				Enabled: tt.enabled, MaxBufferSize: 1, FlushSize: 1, FlushInterval: configtypes.Duration(time.Hour),
			}
			registry := prometheus.NewRegistry()
			node, err := centrifuge.New(centrifuge.Config{Metrics: centrifuge.MetricsConfig{RegistererGatherer: registry}})
			require.NoError(b, err)
			a := &App{cfg: cfg, node: node, clientHandler: client.NewHandler(node, container, nil, nil, nil)}
			if tt.enabled {
				a.analyticsProjector, err = analytics.NewProjector(cfg.ClickHouseAnalytics, func(channel string) string {
					ns, _ := container.OperationNamespace(channel)
					return ns
				}, container.RPCNamespace)
				require.NoError(b, err)
				metrics, err := analytics.NewMetrics(registry, false)
				require.NoError(b, err)
				release := make(chan struct{})
				a.analyticsExporter = analytics.NewExporter(cfg.ClickHouseAnalytics.Export, publicationBenchmarkSink{release: release}, metrics)
				b.Cleanup(func() {
					close(release)
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					require.NoError(b, a.analyticsExporter.Shutdown(ctx))
				})
			}
			a.setupAnalyticsProducers(nil)
			require.NoError(b, node.Run())
			b.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				require.NoError(b, node.Shutdown(ctx))
			})

			// Prime the broker and verify the benchmark state. In the full case
			// the first publication fills the queue and the second drops.
			for range 2 {
				result, err := node.Publish(channel, payload)
				require.NoError(b, err)
				require.False(b, result.Suppressed)
			}
			before := benchmarkPublicationDrops(b, registry)
			if tt.enabled {
				require.Equal(b, float64(1), before)
			} else {
				require.Zero(b, before)
			}

			b.ReportAllocs()
			for b.Loop() {
				result, err := node.Publish(channel, payload)
				if err != nil || result.Suppressed {
					b.Fatalf("publishing failed: result=%+v error=%v", result, err)
				}
			}
			after := benchmarkPublicationDrops(b, registry)
			if tt.enabled {
				require.Equal(b, float64(b.N), after-before)
			} else {
				require.Zero(b, after)
			}
		})
	}
}

func benchmarkPublicationDrops(b *testing.B, registry *prometheus.Registry) float64 {
	b.Helper()
	families, err := registry.Gather()
	require.NoError(b, err)
	name := prometheus.BuildFQName(brand.Ident(), "clickhouse_analytics", "drop_count")
	for _, family := range families {
		if family.GetName() == name {
			metrics := family.GetMetric()
			require.Len(b, metrics, 1)
			require.Equal(b, configtypes.AnalyticsPublications, metrics[0].GetLabel()[0].GetValue())
			return metrics[0].GetCounter().GetValue()
		}
	}
	return 0
}
