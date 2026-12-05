// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestPostgresBrokerScalingConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"broker":{"enabled":true,"type":"postgres","postgres":{"dsn":"postgres://primary/db",
			"replica":{"enabled":true,"dsn":["postgres://replica/db"]},
			"broker_fanout":{"enabled":true,"type":"nats","nats":{"url":"nats://relay:4222"}}}},
		"map_brokers":[{"name":"geo","enabled":true,"type":"postgres","postgres":{"dsn":"postgres://primary/db",
			"broker_fanout":{"enabled":true,"type":"redis","redis":{"address":["redis://relay:6379"]}}}}]
	}`), 0600))
	t.Setenv(brand.EnvVar("MAP_BROKERS_GEO_POSTGRES_BROKER_FANOUT_ADVISORY_LOCK_BASE_ID"), "700")
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.Empty(t, meta.UnknownEnvs)
	require.NoError(t, cfg.Validate())
	require.Equal(t, []string{"postgres://replica/db"}, cfg.Broker.Postgres.Replica.DSN)
	require.Equal(t, "nats://relay:4222", cfg.Broker.Postgres.BrokerFanout.Nats.URL)
	require.Equal(t, int64(700), cfg.MapBrokers[0].Postgres.BrokerFanout.AdvisoryLockBaseID)
	require.Equal(t, []string{"redis://relay:6379"}, cfg.MapBrokers[0].Postgres.BrokerFanout.Redis.Address)
}

func TestPostgresFanoutLockRanges(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Broker.Enabled, cfg.Broker.Type = true, "postgres"
	cfg.Broker.Postgres.DSN = "postgres://primary/db"
	cfg.Broker.Postgres.BrokerFanout = configtypes.PostgresBrokerFanout{Enabled: true, Type: "redis"}
	cfg.MapBroker.Type = "postgres"
	cfg.MapBroker.Postgres.DSN = cfg.Broker.Postgres.DSN
	cfg.MapBroker.Postgres.BrokerFanout = configtypes.PostgresBrokerFanout{Enabled: true, Type: "nats"}
	require.NoError(t, cfg.Validate())
	cfg.Brokers = configtypes.NamedBrokers{{Name: "second", Broker: cfg.Broker}}
	require.ErrorContains(t, cfg.Validate(), "overlapping")
	cfg.Brokers[0].Postgres.BrokerFanout.AdvisoryLockBaseID = configtypes.PostgresStreamLockBase + int64(cfg.Broker.Postgres.NumShards) - 1
	require.ErrorContains(t, cfg.Validate(), "overlapping")
	cfg.Brokers[0].Postgres.BrokerFanout.AdvisoryLockBaseID++
	require.NoError(t, cfg.Validate())
	cfg.MapBroker.Postgres.BrokerFanout.AdvisoryLockBaseID = configtypes.PostgresStreamLockBase
	require.ErrorContains(t, cfg.Validate(), "overlapping")
	cfg.MapBroker.Postgres.DSN = "postgres://other/db"
	require.NoError(t, cfg.Validate())
	cfg.MapBroker.Postgres.BrokerFanout.AdvisoryLockBaseID = math.MaxInt64
	require.ErrorContains(t, cfg.Validate(), "overflows")
	cfg.MapBroker.Postgres.BrokerFanout.Type = "postgres"
	require.ErrorContains(t, cfg.Validate(), "redis or nats")
}

func TestPostgresReplicaValidationAndReload(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MapBroker.Type = "postgres"
	cfg.MapBroker.Postgres.DSN = "postgres://primary/db"
	original := cfg
	cfg.MapBroker.Postgres.Replica.Enabled = true
	require.ErrorContains(t, cfg.Validate(), "requires both")
	cfg.MapBroker.Postgres.Replica.DSN = []string{"postgres://broken:%00@"}
	err := cfg.Validate()
	require.ErrorContains(t, err, "replica.dsn[0]")
	require.NotContains(t, err.Error(), "broken")
	cfg.MapBroker.Postgres.Replica.DSN = []string{"postgres://replica/db"}
	require.NoError(t, cfg.Validate())
	require.True(t, original.PostgresScalingChanged(&cfg))
	next := cfg
	next.MapBroker.Postgres.NumShards++
	require.True(t, cfg.PostgresScalingChanged(&next))
	next = cfg
	next.Client.AllowAnonymousConnectWithoutToken = true
	require.False(t, cfg.PostgresScalingChanged(&next))
	cfg.MapBroker.Postgres.Replica.Enabled = false
	require.ErrorContains(t, cfg.Validate(), "requires both")
}
