//go:build integration

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package app

import (
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/pgtest"
)

const (
	pgTopologyStreamLock = int64(73240001)
	pgTopologyMapLock    = int64(73240002)
)

func startPGTopologyApp(t *testing.T, primaryDSN, standbyDSN, name, fanout string) *App {
	t.Helper()
	primary := pgTopologyDSNParam(t, primaryDSN, "application_name", name)
	var replica, streamFanout, mapFanout string
	if standbyDSN != "" {
		replica = fmt.Sprintf(`,"replica":{"enabled":true,"dsn":[%q]}`, standbyDSN)
	}
	if fanout != "" {
		var endpoint string
		switch fanout {
		case "redis":
			addr := os.Getenv("CEDRAZEKA_TEST_PG_REDIS_ADDR")
			require.NotEmpty(t, addr)
			endpoint = fmt.Sprintf(`"redis":{"address":%q,"prefix":"topology"}`, addr)
		case "nats":
			url := os.Getenv("CEDRAZEKA_TEST_PG_NATS_URL")
			require.NotEmpty(t, url)
			endpoint = fmt.Sprintf(`"nats":{"url":%q,"prefix":"topology"}`, url)
		default:
			t.Fatalf("unknown fan-out transport %q", fanout)
		}
		streamFanout = fmt.Sprintf(`,"broker_fanout":{"enabled":true,"type":%q,"advisory_lock_base_id":%d,%s}`, fanout, pgTopologyStreamLock, endpoint)
		mapFanout = fmt.Sprintf(`,"broker_fanout":{"enabled":true,"type":%q,"advisory_lock_base_id":%d,%s}`, fanout, pgTopologyMapLock, endpoint)
	}
	cfg := fmt.Sprintf(`{
		"client":{"token":{"hmac_secret_key":"secret"}},
		"http_api":{"key":"api-key"},
		"http_server":{"address":"127.0.0.1"},
		"usage_stats":{"disabled":true},
		"broker":{"enabled":true,"type":"postgres","postgres":{"dsn":%q,"table_prefix":"top","num_shards":1,"outbox":{"poll_interval":"50ms"}%s%s}},
		"map_broker":{"type":"postgres","postgres":{"dsn":%q,"table_prefix":"top","num_shards":1,"outbox":{"poll_interval":"50ms"}%s%s}},
		"channel":{
			"without_namespace":{"allow_subscribe_for_client":true,"allow_history_for_subscriber":true,"force_positioning":true,"history_size":32,"history_ttl":"10m","allow_recovery":true},
			"namespaces":[{"name":"map","subscription_type":"map","map":{"mode":"persistent"},"allow_subscribe_for_client":true}]
		}
	}`, primary, replica, streamFanout, primary, replica, mapFanout)
	app, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, app.Start())
	return app
}

func pgTopologyDSNParam(t *testing.T, dsn, key, value string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	query := u.Query()
	query.Set(key, value)
	u.RawQuery = query.Encode()
	return u.String()
}

// TestPostgresTopologyPollBenchmark measures fixed-duration SQL workload. Copy
// this file to the baseline checkout and select direct mode for the baseline.
func TestPostgresTopologyPollBenchmark(t *testing.T) {
	mode := os.Getenv("CEDRAZEKA_TEST_PG_POLL_MODE")
	if mode == "" {
		t.Skip("set CEDRAZEKA_TEST_PG_POLL_MODE=direct, redis, or nats in the PostgreSQL topology runner")
	}
	require.NotEmpty(t, os.Getenv("CEDRAZEKA_TEST_PG_STANDBY"))
	require.NotEmpty(t, os.Getenv("CENTRIFUGE_POSTGRES_URL"))
	dsn := pgtest.SchemaDSN(t)
	conn, err := pgx.Connect(t.Context(), dsn)
	require.NoError(t, err)
	defer func() { _ = conn.Close(t.Context()) }()
	_, err = conn.Exec(t.Context(), "CREATE EXTENSION IF NOT EXISTS pg_stat_statements WITH SCHEMA public")
	require.NoError(t, err)

	pollCount := func(table string) int64 {
		var count int64
		err := conn.QueryRow(t.Context(), `
			SELECT coalesce(sum(calls), 0)::bigint FROM public.pg_stat_statements
			WHERE query LIKE '%SELECT id, shard_id, channel, channel_offset%'
			  AND query LIKE '%FROM ' || $1 || '%'
		`, table).Scan(&count)
		require.NoError(t, err)
		return count
	}

	fanout := mode
	if mode == "direct" {
		fanout = ""
	}
	startPGTopologyApp(t, dsn, "", "bench-node-a", fanout)
	startPGTopologyApp(t, dsn, "", "bench-node-b", fanout)
	time.Sleep(time.Second)
	beforeStream, beforeMap := pollCount("top_stream"), pollCount("top_map_stream")
	start := time.Now()
	time.Sleep(2 * time.Second)
	streamPolls, mapPolls := pollCount("top_stream")-beforeStream, pollCount("top_map_stream")-beforeMap
	elapsed := time.Since(start)
	require.Positive(t, streamPolls)
	require.Positive(t, mapPolls)
	t.Logf("mode=%s nodes=2 shards_per_broker=1 poll_interval=50ms observation=%s stream_polls=%d map_polls=%d total_polls_per_second=%.2f", mode, elapsed.Round(time.Millisecond), streamPolls, mapPolls, float64(streamPolls+mapPolls)/elapsed.Seconds())
}
