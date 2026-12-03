// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package app

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
)

func TestAnalyticsAppStartup(t *testing.T) {
	raw := os.Getenv("CEDRAZEKA_ANALYTICS_TEST_CLICKHOUSE")
	if raw == "" {
		t.Skip("run bash test/analytics/run.sh for disposable loopback databases")
	}
	dsn, _, _ := strings.Cut(raw, ",")
	pgDSN := os.Getenv("CEDRAZEKA_ANALYTICS_TEST_POSTGRES")
	for dsn, scheme := range map[string]string{dsn: "tcp", pgDSN: "postgres"} {
		address, err := url.Parse(dsn)
		require.NoError(t, err)
		require.Equal(t, scheme, address.Scheme)
		require.Contains(t, []string{"127.0.0.1", "::1", "localhost"}, address.Hostname())
		if scheme == "tcp" {
			require.Empty(t, address.RawQuery)
		}
	}
	options, err := clickhouse.ParseDSN(dsn)
	require.NoError(t, err)
	ch, err := clickhouse.Open(options)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ch.Close()) })

	for _, scenario := range []struct {
		name                string
		analytics, snapshot bool
		tables              []string
	}{
		{"analytics without admin or PostgreSQL", true, false, []string{"connections"}},
		{"snapshots without analytics exports", false, true, []string{"snapshot_channels", "snapshot_connections"}},
		{"analytics and snapshots", true, true, []string{"connections", "snapshot_channels", "snapshot_connections"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			db := "analytics_app_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			require.NoError(t, ch.Exec(ctx, "CREATE DATABASE "+db))
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				require.NoError(t, ch.Exec(ctx, "DROP DATABASE "+db+" SYNC"))
			})

			cfg := config.DefaultConfig()
			cfg.UsageStats.Disabled = true
			cfg.ClickHouseAnalytics.Enabled = true
			cfg.ClickHouseAnalytics.ClickHouseDSN = []string{dsn}
			cfg.ClickHouseAnalytics.ClickHouseDatabase = db
			cfg.ClickHouseAnalytics.Export.Connections.Enabled = scenario.analytics
			cfg.ClickHouseAnalytics.Snapshots.Enabled = scenario.snapshot
			cfg.Admin.Enabled = scenario.snapshot
			if scenario.snapshot {
				cfg.Admin.Password = "test_admin"
				cfg.Admin.Secret = "test_secret"
				cfg.Database.Enabled = true
				cfg.Database.PostgreSQL.DSN = pgDSN
			}
			data, err := json.Marshal(cfg)
			require.NoError(t, err)
			a, err := newTestApp(t, string(data))
			require.NoError(t, err)
			require.NoError(t, a.Start())
			require.Equal(t, scenario.snapshot, a.snapshots != nil)
			var tables []struct {
				Name string `ch:"name"`
			}
			require.NoError(t, ch.Select(ctx, &tables,
				"SELECT name FROM system.tables WHERE database = ? AND name != 'analytics_schema_versions' ORDER BY name", db))
			var names []string
			for _, table := range tables {
				names = append(names, table.Name)
			}
			require.Equal(t, scenario.tables, names)
			code, err := a.Shutdown(ExitStop, 0)
			require.NoError(t, err)
			require.Zero(t, code)
		})
	}
}
