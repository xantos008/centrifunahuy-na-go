//go:build integration

// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
)

func TestRedisTopologyGroupedMetricExport(t *testing.T) {
	redisTopologyEnabled(t)
	nodes := redisTopologyCluster(t)
	seed := nodes[0]
	for _, tc := range []struct {
		mode   brand.Mode
		native bool
	}{
		{mode: brand.ModeDefault},
		{mode: brand.ModeCentrifugo, native: true},
	} {
		t.Run(tc.mode.String(), func(t *testing.T) {
			previous := brand.Current()
			brand.Set(tc.mode)
			t.Cleanup(func() { brand.Set(previous) })
			t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "0")
			collector := startMountedOTLPCollector(t, "http/protobuf")
			redis := fmt.Sprintf(`"cluster_address":[%q],"sharded_pub_sub_partitions":16,"group_sharded_pub_sub_by_node":true`, seed.addr())
			cfg := fmt.Sprintf(`{
				"http_server":{"address":"127.0.0.1"},
				"usage_stats":{"disabled":true},
				"prometheus":{"enabled":true,"native_histograms":%t},
				"opentelemetry":{"enabled":true,"metrics":true},
				"client":{"token":{"hmac_secret_key":"secret"}},
				"engine":{"type":"redis","redis":{"prefix":"metrics-stream",%s}},
				"map_broker":{"type":"redis","redis":{"prefix":"metrics-map",%s}},
				"channel":{
					"without_namespace":{"allow_subscribe_for_client":true},
					"namespaces":[{"name":"maps","subscription_type":"map","allow_subscribe_for_client":true,"map":{"mode":"persistent"}}]
				}
			}`, tc.native, redis, redis)
			a, err := newTestApp(t, cfg)
			require.NoError(t, err)
			require.NoError(t, a.Start())
			stream := namedEngineConnect(t, httpAddr(t, a))
			keyed := namedEngineConnect(t, httpAddr(t, a))
			namedEngineSubscribe(t, stream, 2, "room", "")
			namedEngineSubscribe(t, keyed, 2, "maps:room", `,"type":1,"phase":2`)

			redisTopologyServingCluster(t, nodes)
			shards, ok := seed.shards(t)
			require.True(t, ok)
			shard := shards[0]
			require.Equal(t, "OK", shard.replica.must(t, "CLUSTER", "FAILOVER"))
			require.Eventually(t, func() bool {
				current, ok := seed.shards(t)
				return ok && redisTopologySlotOwner(current, shard.first).primary == shard.replica
			}, 25*time.Second, 100*time.Millisecond)

			ident := brand.Ident()
			for _, subsystem := range []string{"broker", "map_broker"} {
				prefix := ident + "_" + subsystem + "_redis_node_grouped_"
				redisGroupedMetricExport(t, a, collector, prefix, tc.native)
			}
		})
	}
}

func redisGroupedMetricExport(t *testing.T, a *App, collector *mountedOTLPCollector, prefix string, native bool) {
	t.Helper()
	rebuild := prefix + "topology_rebuild_count"
	gap := prefix + "topology_change_gap_seconds"
	require.Eventually(t, func() bool {
		prom := scrapePrometheusMetrics(t, a)
		for _, sample := range prom[rebuild].GetMetric() {
			if sample.GetCounter().GetValue() > 0 && len(prom[gap].GetMetric()) != 0 {
				return true
			}
		}
		return false
	}, 20*time.Second, 100*time.Millisecond, rebuild)
	families := scrapePrometheusMetrics(t, a)
	require.Equal(t, dto.MetricType_COUNTER, families[rebuild].GetType())
	require.Equal(t, dto.MetricType_HISTOGRAM, families[gap].GetType())

	req, observed := waitMountedOTLP(t, collector, func(metrics map[string]*metricspb.Metric) bool {
		histogram := metrics[gap]
		return mountedOTLPTotal(metrics[rebuild].GetSum().GetDataPoints()) > 0 &&
			(len(histogram.GetHistogram().GetDataPoints()) > 0 || len(histogram.GetExponentialHistogram().GetDataPoints()) > 0)
	})
	resource := mountedOTLPAttrs(req.GetResourceMetrics()[0].GetResource().GetAttributes())
	require.Equal(t, brand.Ident(), resource["service.name"])
	require.Equal(t, a.node.ID(), resource["service.instance.id"])
	sum := observed[rebuild].GetSum()
	require.True(t, sum.GetIsMonotonic())
	require.Equal(t, metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE, sum.GetAggregationTemporality())
	for _, p := range sum.GetDataPoints() {
		labels := mountedOTLPAttrs(p.GetAttributes())
		require.Len(t, labels, 3)
		require.Contains(t, labels, "broker_name")
		require.Contains(t, []string{"poll", "sunsubscribe"}, labels["trigger"])
		require.Contains(t, []string{"success", "error"}, labels["result"])
	}
	if native {
		require.Nil(t, observed[gap].GetHistogram())
		points := observed[gap].GetExponentialHistogram().GetDataPoints()
		require.Len(t, points, 1)
		require.Positive(t, points[0].GetCount())
		require.Contains(t, mountedOTLPAttrs(points[0].GetAttributes()), "broker_name")
	} else {
		require.Nil(t, observed[gap].GetExponentialHistogram())
		points := observed[gap].GetHistogram().GetDataPoints()
		require.Len(t, points, 1)
		require.Positive(t, points[0].GetCount())
		require.Contains(t, mountedOTLPAttrs(points[0].GetAttributes()), "broker_name")
	}
}
