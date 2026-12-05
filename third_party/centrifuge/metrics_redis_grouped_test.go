// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"fmt"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

func testRedisGroupedMetricsRegistration(t *testing.T) {
	for _, ns := range []string{"cedrazeka", "centrifugo"} {
		for _, native := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/native=%t", ns, native), func(t *testing.T) {
				registry := prometheus.NewPedanticRegistry()
				cfg := MetricsConfig{MetricsNamespace: ns, RegistererGatherer: registry, EnableNativeHistograms: native}
				m, err := newMetricsRegistry(cfg)
				require.NoError(t, err)
				all, err := registry.Gather()
				require.NoError(t, err)
				for _, family := range all {
					require.NotContains(t, family.GetName(), "_redis_node_grouped_", "series is exported before an observation")
				}
				second, err := newMetricsRegistry(cfg)
				require.NoError(t, err)
				m.brokerGrouped.rebuild.WithLabelValues("named", "sunsubscribe", "success").Inc()
				second.brokerGrouped.rebuild.WithLabelValues("named", "sunsubscribe", "success").Inc()
				m.mapBrokerGrouped.rebuild.WithLabelValues("named", "sunsubscribe", "success").Add(2)
				for _, metrics := range []redisGroupedMetrics{m.brokerGrouped, m.mapBrokerGrouped} {
					metrics.errors.WithLabelValues("named", "detect", "cluster_slots").Inc()
					metrics.unknown.WithLabelValues("named").Inc()
					metrics.gap.WithLabelValues("named").Observe(0.025)
				}
				expected := map[string]map[string]string{
					"topology_rebuild_count":      {"broker_name": "named", "trigger": "sunsubscribe", "result": "success"},
					"topology_error_count":        {"broker_name": "named", "op": "detect", "stage": "cluster_slots"},
					"unknown_slot_owner_count":    {"broker_name": "named"},
					"topology_change_gap_seconds": {"broker_name": "named"},
				}
				all, err = registry.Gather()
				require.NoError(t, err)
				totals := make(map[string]int)
				for _, family := range all {
					name, suffix, ok := strings.Cut(family.GetName(), "_redis_node_grouped_")
					if !ok {
						continue
					}
					require.Contains(t, []string{ns + "_broker", ns + "_map_broker"}, name)
					totals[name]++
					require.Contains(t, expected, suffix)
					require.Len(t, family.GetMetric(), 1)
					sample := family.GetMetric()[0]
					labels := make(map[string]string)
					for _, label := range sample.GetLabel() {
						labels[label.GetName()] = label.GetValue()
					}
					require.Equal(t, expected[suffix], labels)
					if suffix == "topology_change_gap_seconds" {
						require.Equal(t, dto.MetricType_HISTOGRAM, family.GetType())
						histogram := sample.GetHistogram()
						require.EqualValues(t, 1, histogram.GetSampleCount())
						require.InDelta(t, 0.025, histogram.GetSampleSum(), 0.001)
						require.Equal(t, native, histogram.Schema != nil)
					} else {
						require.Equal(t, dto.MetricType_COUNTER, family.GetType())
						want := 1.0
						if suffix == "topology_rebuild_count" {
							want = 2
						}
						require.Equal(t, want, sample.GetCounter().GetValue())
					}
				}
				require.Equal(t, map[string]int{ns + "_broker": 4, ns + "_map_broker": 4}, totals)
			})
		}
	}
}
