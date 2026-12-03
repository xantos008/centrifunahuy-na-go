// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configredact"
)

func TestAnalyticsConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(file, []byte(`{
		"clickhouse_analytics": {
			"enabled":true, "clickhouse_dsn":["tcp://dev:fixture-password@127.0.0.1:9000/events"],
			"suppress_fields":["labels"], "export":{
				"connections":{"enabled":true,"ttl":"12 DAY","export_users":["fixture-user"],"http_headers":["Origin"]},
				"publications":{"export_channels":["fixture-channel"]}
			}
		}
	}`), 0600))
	for _, mode := range []brand.Mode{brand.ModeDefault, brand.ModeCentrifugo} {
		t.Run(string(mode), func(t *testing.T) {
			old := brand.Current()
			brand.Set(mode)
			t.Cleanup(func() { brand.Set(old) })
			t.Setenv(brand.EnvVar("CLICKHOUSE_ANALYTICS_EXPORT_PUBLICATIONS_ENABLED"), "true")
			cfg, meta := getConfig(t, file)
			require.Empty(t, meta.UnknownEnvs)
			require.Empty(t, meta.UnknownKeys)
			require.NoError(t, cfg.Validate())
			ch := cfg.ClickHouseAnalytics
			require.Equal(t, []string{"connections", "publications"}, ch.Export.EnabledKinds())
			require.Equal(t, "12 DAY", ch.Export.Connections.TTL)
			require.Equal(t, 10*time.Second, time.Duration(ch.Export.Publications.FlushInterval))
			require.Equal(t, "7 DAY", ch.Export.Publications.TTL)
			require.Equal(t, []string{"fixture-user"}, ch.Export.Connections.ExportUsers)
			require.Equal(t, []string{"Origin"}, ch.Export.Connections.HTTPHeaders)
			require.Equal(t, []string{"labels"}, ch.SuppressFields)
			require.False(t, ch.FlightRecorderEnabled())
			defaults, err := ViewDefaults()
			require.NoError(t, err)
			for _, view := range []configredact.Response{configredact.Build(cfg, defaults, configredact.Options{}), configredact.BuildAdmin(cfg, defaults, true)} {
				b, err := json.Marshal(view)
				require.NoError(t, err)
				for _, pii := range []string{"fixture-user", "fixture-channel", "fixture-password"} {
					require.NotContains(t, string(b), pii)
				}
			}
		})
	}
}

func TestAnalyticsFlightRecorderConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(file, []byte(`{
		"clickhouse_analytics": {
			"enabled":true, "clickhouse_dsn":["tcp://127.0.0.1:9000/events"],
			"flight_recorder":{"enabled":true}
		}
	}`), 0600))
	cfg, meta := getConfig(t, file)
	require.Empty(t, meta.UnknownKeys)
	require.NoError(t, cfg.Validate())
	require.True(t, cfg.ClickHouseAnalytics.FlightRecorder.Enabled)
	require.False(t, cfg.ClickHouseAnalytics.FlightRecorderEnabled())

	t.Setenv(brand.EnvVar("CLICKHOUSE_ANALYTICS_EXPORT_OPERATIONS_ENABLED"), "true")
	cfg, meta = getConfig(t, file)
	require.Empty(t, meta.UnknownEnvs)
	require.NoError(t, cfg.Validate())
	require.True(t, cfg.ClickHouseAnalytics.FlightRecorderEnabled())

	t.Setenv(brand.EnvVar("CLICKHOUSE_ANALYTICS_FLIGHT_RECORDER_ENABLED"), "false")
	cfg, meta = getConfig(t, file)
	require.Empty(t, meta.UnknownEnvs)
	require.False(t, cfg.ClickHouseAnalytics.FlightRecorderEnabled())
}
