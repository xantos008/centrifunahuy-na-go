// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestChannelStateConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
  "engine":{"type":"redis"},
  "channel":{
    "namespaces":[{"name":"chat","state_proxy_enabled":true,"presence":true}],
    "proxy":{"state":{"endpoint":"http://localhost:3000/channel_state"}}
  }
}`), 0o600))
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.NoError(t, cfg.Validate())
	require.True(t, cfg.HasChannelState())
	require.Equal(t, configtypes.ChannelState{VacatedEventDelay: configtypes.Duration(5 * time.Second), NumPartitions: 128}, cfg.Engine.Redis.ChannelState)
	require.Equal(t, cfg.Engine.Redis.ChannelState, cfg.PresenceManager.Redis.ChannelState)

	for _, tt := range []struct {
		name   string
		change func(*Config)
		want   string
	}{
		{"without_presence", func(c *Config) { c.Channel.Namespaces[0].Presence = false }, "state_proxy_enabled requires presence"},
		{"without_endpoint", func(c *Config) { c.Channel.Proxy.State.Endpoint = "" }, "channel.proxy.state: endpoint not set"},
		{"memory_engine", func(c *Config) { c.Engine.Type = "memory" }, "requires a Redis presence manager"},
		{"memory_override", func(c *Config) { c.PresenceManager.Enabled = true }, "requires a Redis presence manager"},
		{"zero_partitions", func(c *Config) { c.Engine.Redis.ChannelState.NumPartitions = 0 }, "engine.redis.channel_state.num_partitions"},
		{"large_partition_count", func(c *Config) { c.Engine.Redis.ChannelState.NumPartitions = 1025 }, "num_partitions must be between 1 and 1024"},
		{"negative_vacated_delay", func(c *Config) { c.Engine.Redis.ChannelState.VacatedEventDelay = -1 }, "engine.redis.channel_state.vacated_event_delay"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, _ := getConfig(t, path)
			tt.change(&cfg)
			require.ErrorContains(t, cfg.Validate(), tt.want)
		})
	}

	cfg.Engine.Type = "memory"
	cfg.PresenceManager.Enabled = true
	cfg.PresenceManager.Type = "redis"
	cfg.Engine.Redis.ChannelState.NumPartitions = 0
	cfg.PresenceManager.Redis.ChannelState = configtypes.ChannelState{NumPartitions: 1}
	cfg.Channel.WithoutNamespace.StateProxyEnabled = true
	cfg.Channel.WithoutNamespace.Presence = true
	require.NoError(t, cfg.Validate())
	presence, ok := cfg.ChannelStatePresence()
	require.True(t, ok)
	require.Equal(t, configtypes.ChannelState{NumPartitions: 1}, presence.ChannelState)
	cfg.PresenceManager.Redis.ChannelState.NumPartitions = 0
	require.ErrorContains(t, cfg.Validate(), "presence_manager.redis.channel_state.num_partitions")
}

func TestNamedChannelStateConfiguration(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Channel.Proxy.State.Endpoint = "http://localhost:3000/channel_state"
	cfg.Channel.Namespaces = configtypes.ChannelNamespaces{{
		Name: "chat",
		ChannelOptions: configtypes.ChannelOptions{
			Presence: true, StateProxyEnabled: true, PresenceManagerName: "named",
		},
	}}
	cfg.PresenceManagers = configtypes.NamedPresenceManagers{{
		Name: "named",
		PresenceManager: configtypes.PresenceManager{
			Enabled: true, Type: "redis",
			Redis: configtypes.RedisPresenceManager{
				RedisPresenceManagerCommon: configtypes.RedisPresenceManagerCommon{
					ChannelState: configtypes.ChannelState{NumPartitions: 3},
				},
			},
		},
	}}

	require.NoError(t, cfg.Validate(), "named route works with the default memory presence manager")
	require.True(t, cfg.HasChannelState())
	require.True(t, cfg.HasChannelStateFor("named"))
	require.False(t, cfg.HasChannelStateFor(""))
	presence, ok := cfg.ChannelStatePresenceFor("named")
	require.True(t, ok)
	require.Equal(t, 3, presence.ChannelState.NumPartitions)

	cfg.PresenceManagers[0].Redis.ChannelState.NumPartitions = 0
	require.ErrorContains(t, cfg.Validate(), "presence_managers \"named\" redis.channel_state.num_partitions")
}
