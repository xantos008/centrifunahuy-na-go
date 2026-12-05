// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/revocation"
)

func TestPostgresTopologySharedDatabasePools(t *testing.T) {
	top := openPGTopology(t)
	top.standbyReplay(t, true)
	defer top.standbyReplay(t, false)

	a, err := newTestApp(t, fmt.Sprintf(`{
		"http_server":{"address":"127.0.0.1"},
		"prometheus":{"enabled":true},
		"database":{"enabled":true,"postgresql":{"dsn":%q,"replica_dsn":[%q],"pool_max_size":1}},
		"user_block":{"storage_type":"database"},
		"token_revoke":{"storage_type":"database"},
		"user_tokens_invalidate":{"storage_type":"database"},
		"usage_stats":{"disabled":true}
	}`, top.primaryDSN, top.standbyDSN))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	require.NoError(t, a.revocation.Apply(t.Context(), revocation.Rule{Kind: revocation.Block, Subject: "blocked-test-user"}, false))
	require.NoError(t, a.revocation.Load(t.Context()))
	blocked, err := a.revocation.Blocked("blocked-test-user")
	require.NoError(t, err)
	require.True(t, blocked)

	primary := a.database.Primary()
	acquired, err := primary.Acquire(t.Context())
	require.NoError(t, err)
	defer acquired.Release()
	waitCtx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = primary.Acquire(waitCtx)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	body := scrapeDatabaseMetrics(t, a)
	prefix := brand.Ident() + "_database_pool_"
	require.Contains(t, body, prefix+`acquired_conns{pool="primary"} 1`)
	require.Contains(t, body, prefix+`canceled_acquires_total{pool="primary"} 1`)
	require.Contains(t, body, prefix+`acquires_total{pool="replica_0"} 0`)
	require.Contains(t, body, prefix+`max_conns{pool="replica_0"} 1`)

	stat := primary.Stat()
	require.Positive(t, stat.EmptyAcquireWaitTime())
	require.Greater(t, stat.AcquireDuration(), stat.EmptyAcquireWaitTime())
	families := scrapePrometheusMetrics(t, a)
	waitSeconds := make(map[string]float64)
	for _, sample := range families[prefix+"acquire_wait_seconds_total"].GetMetric() {
		require.Len(t, sample.GetLabel(), 1)
		require.Equal(t, "pool", sample.GetLabel()[0].GetName())
		waitSeconds[sample.GetLabel()[0].GetValue()] = sample.GetCounter().GetValue()
	}
	require.Equal(t, map[string]float64{"primary": stat.EmptyAcquireWaitTime().Seconds(), "replica_0": 0}, waitSeconds)
}
