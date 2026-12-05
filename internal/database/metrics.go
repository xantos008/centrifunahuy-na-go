// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package database

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
)

var metricDefinitions = [...]struct {
	name  string
	help  string
	typ   prometheus.ValueType
	value func(*pgxpool.Stat) float64
}{
	{"max_conns", "Maximum size of the PostgreSQL connection pool.", prometheus.GaugeValue, func(s *pgxpool.Stat) float64 { return float64(s.MaxConns()) }},
	{"total_conns", "Current number of connections in the PostgreSQL connection pool.", prometheus.GaugeValue, func(s *pgxpool.Stat) float64 { return float64(s.TotalConns()) }},
	{"idle_conns", "Number of idle connections in the PostgreSQL connection pool.", prometheus.GaugeValue, func(s *pgxpool.Stat) float64 { return float64(s.IdleConns()) }},
	{"acquired_conns", "Number of acquired connections in the PostgreSQL connection pool.", prometheus.GaugeValue, func(s *pgxpool.Stat) float64 { return float64(s.AcquiredConns()) }},
	{"acquires_total", "Total successful PostgreSQL connection acquires.", prometheus.CounterValue, func(s *pgxpool.Stat) float64 { return float64(s.AcquireCount()) }},
	{"empty_acquires_total", "Total successful PostgreSQL connection acquires that waited for a connection.", prometheus.CounterValue, func(s *pgxpool.Stat) float64 { return float64(s.EmptyAcquireCount()) }},
	{"canceled_acquires_total", "Total PostgreSQL connection acquires canceled by a context.", prometheus.CounterValue, func(s *pgxpool.Stat) float64 { return float64(s.CanceledAcquireCount()) }},
	{"acquire_wait_seconds_total", "Total time spent waiting for successful PostgreSQL connection acquires in seconds.", prometheus.CounterValue, func(s *pgxpool.Stat) float64 { return s.EmptyAcquireWaitTime().Seconds() }},
}

type poolMetrics struct {
	pools *Pools
	descs [len(metricDefinitions)]*prometheus.Desc
}

// Metrics reports connection statistics without contacting a database. Pool
// names depend only on their roles and configuration indices.
func (p *Pools) Metrics() prometheus.Collector {
	c := &poolMetrics{pools: p}
	for i, metric := range metricDefinitions {
		c.descs[i] = prometheus.NewDesc(
			prometheus.BuildFQName(brand.Ident(), "database_pool", metric.name),
			metric.help, []string{"pool"}, nil,
		)
	}
	return c
}

func (c *poolMetrics) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range c.descs {
		ch <- desc
	}
}

func (c *poolMetrics) Collect(ch chan<- prometheus.Metric) {
	for _, entry := range c.pools.all {
		stat := entry.pool.Stat()
		for i, metric := range metricDefinitions {
			ch <- prometheus.MustNewConstMetric(c.descs[i], metric.typ, metric.value(stat), entry.name)
		}
	}
}
