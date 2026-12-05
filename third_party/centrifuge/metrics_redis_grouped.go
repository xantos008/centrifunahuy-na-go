// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"errors"

	"github.com/prometheus/client_golang/prometheus"
)

type redisGroupedMetrics struct {
	rebuild *prometheus.CounterVec
	errors  *prometheus.CounterVec
	unknown *prometheus.CounterVec
	gap     *prometheus.HistogramVec
}

func newRedisGroupedMetrics(namespace, subsystem string, native bool) redisGroupedMetrics {
	return redisGroupedMetrics{
		rebuild: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "redis_node_grouped_topology_rebuild_count",
			Help:      "Number of node-grouped Redis sharded PUB/SUB topology rebuilds.",
		}, []string{"broker_name", "trigger", "result"}),
		errors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "redis_node_grouped_topology_error_count",
			Help:      "Number of errors reading or applying the Redis Cluster topology for node-grouped PUB/SUB.",
		}, []string{"broker_name", "op", "stage"}),
		unknown: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "redis_node_grouped_unknown_slot_owner_count",
			Help:      "Number of unknown Redis slot owners that triggered a discovery probe.",
		}, []string{"broker_name"}),
		gap: prometheus.NewHistogramVec(nativeHistogramOpts(prometheus.HistogramOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "redis_node_grouped_topology_change_gap_seconds",
			Help:      "Time from node-grouped PUB/SUB subscription teardown to successful re-subscription, in seconds.",
		}, native), []string{"broker_name"}),
	}
}

func (m *redisGroupedMetrics) register(registerer prometheus.Registerer) error {
	return errors.Join(
		registerCollector(registerer, &m.rebuild),
		registerCollector(registerer, &m.errors),
		registerCollector(registerer, &m.unknown),
		registerCollector(registerer, &m.gap),
	)
}
