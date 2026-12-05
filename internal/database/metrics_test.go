// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package database

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func BenchmarkGatherPostgresPoolMetrics(b *testing.B) {
	pools, err := Open(b.Context(), configtypes.DatabasePostgreSQL{
		DSN:        "postgres://127.0.0.1:1/test",
		ReplicaDSN: []string{"postgres://127.0.0.1:2/test"},
	})
	require.NoError(b, err)
	b.Cleanup(pools.Close)

	for _, mode := range []struct {
		name        string
		collectPool bool
	}{
		{"without_pool_metrics", false},
		{"with_two_pools", true},
	} {
		b.Run(mode.name, func(b *testing.B) {
			registry := prometheus.NewRegistry()
			registry.MustRegister(collectors.NewGoCollector())
			if mode.collectPool {
				registry.MustRegister(pools.Metrics())
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := registry.Gather(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
