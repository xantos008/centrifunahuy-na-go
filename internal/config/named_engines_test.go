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
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestNamedEnginesConfigFileAndEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"brokers":[{"name":"pg-stream","enabled":true,"type":"postgres","postgres":{"dsn":"postgres://fixture-user:fixture-password@localhost/fixture-database"}}],
		"presence_managers":[{"name":"online","enabled":true,"type":"redis","redis":{"password":"fixture-password",
			"tls":{"enabled":true,"cert_pem":"fixture-cert","key_pem":"fixture-key","server_ca_pem":"fixture-ca"}}}],
		"map_brokers":[{"name":"keyed","enabled":true,"type":"redis","redis":{"address":"redis://localhost:6380"}},
			{"name":"unrouted","enabled":true,"type":"postgres","postgres":{"dsn":"host=localhost password=fixture-keyword-dsn"}}],
		"controller":{"enabled":true,"type":"nats","nats":{"url":"nats://fixture-user:fixture-password@localhost:4222"}},
		"channel":{"patterns":true,"without_namespace":{"presence_manager_name":"online"},
			"namespaces":[{"name":"maps","pattern":"/maps/:topic","subscription_type":"map","map":{"mode":"persistent","broker_name":"keyed"}},
				{"name":"events","broker_name":"pg-stream"}]}
	}`), 0o600))
	for _, mode := range []brand.Mode{brand.ModeDefault, brand.ModeCentrifugo} {
		t.Run(mode.String(), func(t *testing.T) {
			previous := brand.Current()
			brand.Set(mode)
			t.Cleanup(func() { brand.Set(previous) })
			t.Setenv(brand.EnvVar("BROKERS_PG_STREAM_POSTGRES_POOL_SIZE"), "7")
			t.Setenv(brand.EnvVar("PRESENCE_MANAGERS_ONLINE_REDIS_PRESENCE_TTL"), "90s")
			t.Setenv(brand.EnvVar("CONTROLLER_NATS_DIAL_TIMEOUT"), "3s")

			cfg, meta := getConfig(t, path)
			require.Empty(t, meta.UnknownKeys)
			require.Empty(t, meta.UnknownEnvs)
			require.Len(t, cfg.Brokers, 1)
			require.Equal(t, "postgres", cfg.Brokers[0].Type)
			require.Equal(t, 7, cfg.Brokers[0].Postgres.PoolSize)
			require.Equal(t, 8, cfg.Brokers[0].Postgres.NumShards)
			require.Equal(t, 90*time.Second, cfg.PresenceManagers[0].Redis.PresenceTTL.ToDuration())
			require.Equal(t, brand.Ident(), cfg.PresenceManagers[0].Redis.Prefix)
			require.Equal(t, []string{"redis://localhost:6380"}, cfg.MapBrokers[0].Redis.Address)
			require.Equal(t, time.Second, cfg.MapBrokers[0].Redis.CleanupInterval.ToDuration())
			require.Equal(t, 3*time.Second, cfg.Controller.Nats.DialTimeout.ToDuration())
			require.Equal(t, "nats://fixture-user:fixture-password@localhost:4222", cfg.Controller.Nats.URL)

			container, err := NewContainer(cfg)
			require.NoError(t, err)
			for ch, expected := range map[string][3]string{
				"events:room": {"pg-stream", "", ""},
				"/maps/room":  {"", "", "keyed"},
				"room":        {"", "online", ""},
			} {
				opts, found, err := container.ChannelOptionsRef(ch)
				require.NoError(t, err)
				require.True(t, found, ch)
				require.Equal(t, expected, [3]string{opts.BrokerName, opts.PresenceManagerName, opts.Map.BrokerName}, ch)
			}

			defaults, err := ViewDefaults()
			require.NoError(t, err)
			for _, nonDefaults := range []bool{false, true} {
				data, err := json.Marshal(configredact.BuildAdmin(cfg, defaults, nonDefaults))
				require.NoError(t, err)
				require.Contains(t, string(data), `"value":"unrouted"`)
				require.Contains(t, string(data), brand.EnvVar("PRESENCE_MANAGERS_ONLINE_REDIS_TLS_KEY_PEM"))
				require.NotContains(t, string(data), brand.EnvVar("MAP_BROKERS_UNROUTED_NAME"))
				for _, secret := range []string{"fixture-password", "fixture-user", "fixture-database", "fixture-keyword-dsn", "fixture-cert", "fixture-key", "fixture-ca"} {
					require.NotContains(t, string(data), secret)
				}
			}
		})
	}
}

func TestNestedEngineEnvironmentParseErrorsRedactAssignedValue(t *testing.T) {
	for _, field := range []string{"BROKERS_UPDATES_REDIS_IO_TIMEOUT", "CONTROLLER_NATS_DIAL_TIMEOUT"} {
		t.Run(field, func(t *testing.T) {
			t.Setenv(brand.EnvVar("BROKERS"), "updates")
			t.Setenv(brand.EnvVar(field), "fixture-credential-in-wrong-field")
			_, _, err := GetConfig(nil, "")
			require.ErrorContains(t, err, "invalid value for "+brand.EnvVar(field))
			require.NotContains(t, err.Error(), "fixture-credential-in-wrong-field")
		})
	}
}

func TestNamedEnginesFromEnvironment(t *testing.T) {
	t.Setenv(brand.EnvVar("BROKERS"), "updates")
	t.Setenv(brand.EnvVar("BROKERS_UPDATES_ENABLED"), "true")
	t.Setenv(brand.EnvVar("BROKERS_UPDATES_TYPE"), "nats")
	t.Setenv(brand.EnvVar("PRESENCE_MANAGERS"), `[{"name":"online","enabled":true,"type":"redis"}]`)
	t.Setenv(brand.EnvVar("MAP_BROKERS"), "state")
	t.Setenv(brand.EnvVar("MAP_BROKERS_STATE_ENABLED"), "true")
	t.Setenv(brand.EnvVar("CHANNEL_WITHOUT_NAMESPACE_BROKER_NAME"), "updates")
	t.Setenv(brand.EnvVar("CHANNEL_WITHOUT_NAMESPACE_PRESENCE_MANAGER_NAME"), "online")
	t.Setenv(brand.EnvVar("CHANNEL_WITHOUT_NAMESPACE_MAP_BROKER_NAME"), "state")
	t.Setenv(brand.EnvVar("CONTROLLER_ENABLED"), "true")
	t.Setenv(brand.EnvVar("CONTROLLER_TYPE"), "redis")
	t.Setenv(brand.EnvVar("CONTROLLER_REDIS_ADDRESS"), "redis://localhost:6380")
	cfg, meta := getConfig(t, "")
	require.Empty(t, meta.UnknownEnvs)
	require.NoError(t, cfg.Validate())
	require.Len(t, cfg.MapBrokers, 1)
	require.Equal(t, "memory", cfg.MapBrokers[0].Type)
	require.Equal(t, "nats://localhost:4222", cfg.Brokers[0].Nats.URL)
	require.Equal(t, []string{"redis://127.0.0.1:6379"}, cfg.PresenceManagers[0].Redis.Address)
	require.Equal(t, []string{"redis://localhost:6380"}, cfg.Controller.Redis.Address)
}

func TestNamedEngineEnvironmentParseErrorRedactsArray(t *testing.T) {
	for _, value := range []string{
		`[{"name":"priv","redis":{"password":"fixture-password","io_timeout":"fixture-password"}}]`,
		`[{"name":"priv","redis":{"password":"fixture-password"}}`,
	} {
		t.Setenv(brand.EnvVar("BROKERS"), value)
		_, _, err := GetConfig(nil, "")
		require.ErrorContains(t, err, "invalid named engine JSON array")
		require.NotContains(t, err.Error(), "fixture-password")
	}
}

func TestNamedEnginesValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
		want   string
	}{
		{"missing stream broker", func(c *Config) { c.Channel.WithoutNamespace.BrokerName = "missing" }, "broker_name"},
		{"disabled stream broker", func(c *Config) { c.Brokers[0].Enabled = false }, "broker_name"},
		{"unsupported stream broker", func(c *Config) { c.Brokers[0].Type = "memory" }, "unsupported type"},
		{"invalid name", func(c *Config) { c.MapBrokers[0].Name = "invalid name" }, "name must be"},
		{"duplicate name", func(c *Config) { c.Brokers = append(c.Brokers, c.Brokers[0]) }, "duplicate brokers name"},
		{"ambiguous environment prefix", func(c *Config) { c.Brokers = append(c.Brokers, configtypes.NamedBroker{Name: "PUB_SUB"}) }, "same environment prefix"},
		{"missing postgres broker dsn", func(c *Config) { c.Brokers[0].Type = "postgres" }, "postgres.dsn is required"},
		{"stream history on nats", func(c *Config) { c.Channel.WithoutNamespace.HistorySize = 10 }, "does not support history"},
		{"stream positioning on nats", func(c *Config) { c.Channel.WithoutNamespace.AllowPositioning = true }, "does not support history"},
		{"stream join leave on raw nats", func(c *Config) { c.Channel.WithoutNamespace.JoinLeave = true; c.Brokers[0].Nats.RawMode.Enabled = true }, "does not support join/leave"},
		{"missing presence manager", func(c *Config) { c.Channel.WithoutNamespace.PresenceManagerName = "missing" }, "presence_manager_name"},
		{"unsupported presence manager", func(c *Config) { c.PresenceManagers[0].Type = "memory" }, "unsupported type"},
		{"missing map broker", func(c *Config) { c.Channel.WithoutNamespace.Map.BrokerName = "missing" }, "map.broker_name"},
		{"disabled map broker", func(c *Config) { c.MapBrokers[0].Enabled = false }, "map.broker_name"},
		{"unsupported map broker", func(c *Config) { c.MapBrokers[0].Type = "nats" }, "unsupported type"},
		{"missing postgres map broker dsn", func(c *Config) { c.MapBrokers[0].Type = "postgres" }, "postgres.dsn is required"},
		{"unknown controller", func(c *Config) { c.Controller.Type = "missing" }, "unknown controller type"},
		{"missing postgres controller dsn", func(c *Config) { c.Controller.Type = "postgres" }, "controller.postgres.dsn is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Brokers = configtypes.NamedBrokers{{Name: "pub-sub", Broker: configtypes.Broker{Enabled: true, Type: "nats"}}}
			cfg.PresenceManagers = configtypes.NamedPresenceManagers{{Name: "redis", PresenceManager: configtypes.PresenceManager{Enabled: true, Type: "redis"}}}
			cfg.MapBrokers = configtypes.NamedMapBrokers{{Name: "memory", Enabled: true, MapBroker: configtypes.MapBroker{Type: "memory"}}}
			cfg.Controller.Enabled = true
			cfg.Controller.Type = "redis"
			cfg.Channel.WithoutNamespace.BrokerName = "pub-sub"
			cfg.Channel.WithoutNamespace.PresenceManagerName = "redis"
			cfg.Channel.WithoutNamespace.Map.BrokerName = "memory"
			require.NoError(t, cfg.Validate())
			tc.change(&cfg)
			require.ErrorContains(t, cfg.Validate(), tc.want)
		})
	}
}
