// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestMapCacheConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"map_broker":{"cache":{"enabled":true,"max_channels":0}},
		"map_brokers":[{"name":"cached","enabled":true,"type":"memory","cache":{"enabled":true,"idle_timeout":"-1s"}}],
		"channel":{"namespaces":[
			{"name":"maps","subscription_type":"map","allow_tags_filter":true,
				"map":{"mode":"persistent","broker_name":"cached","full_state_channel_prefix":"frames:","full_state_tick_interval":"0s"}},
			{"name":"frames","allowed_delta_types":["fossil"]}
		]}
	}`), 0o600))
	t.Setenv(brand.EnvVar("MAP_BROKERS_CACHED_CACHE_STREAM_SIZE"), "25")
	t.Setenv(brand.EnvVar("MAP_BROKER_CACHE_SYNC_INTERVAL"), "10s")
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.Empty(t, meta.UnknownEnvs)
	require.NoError(t, cfg.Validate())

	want := configtypes.MapBrokerCache{
		Enabled: true, MaxChannels: 10000, StreamSize: 1000, IdleTimeout: configtypes.Duration(5 * time.Minute),
		SyncInterval: configtypes.Duration(10 * time.Second), SyncConcurrency: 64, SyncBatchSize: 1000,
		LoadTimeout: configtypes.Duration(5 * time.Second),
	}
	require.Equal(t, want, cfg.MapBroker.Cache.WithDefaults())
	require.Len(t, cfg.MapBrokers, 1)
	want.IdleTimeout = configtypes.Duration(-time.Second)
	want.SyncInterval = configtypes.Duration(30 * time.Second)
	want.StreamSize = 25
	require.Equal(t, want, cfg.MapBrokers[0].Cache.WithDefaults())
	require.Equal(t, 250*time.Millisecond, cfg.Channel.Namespaces[0].Map.FullStateInterval())
}

func TestMapCacheValidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*configtypes.MapBrokerCache)
		want   string
	}{
		{"unlimited channels", func(c *configtypes.MapBrokerCache) { c.MaxChannels = -1 }, ""},
		{"disable idle eviction", func(c *configtypes.MapBrokerCache) { c.IdleTimeout = -1 }, ""},
		{"channel limit", func(c *configtypes.MapBrokerCache) { c.MaxChannels = -2 }, "max_channels"},
		{"idle timeout", func(c *configtypes.MapBrokerCache) { c.IdleTimeout = configtypes.Duration(500 * time.Millisecond) }, "idle_timeout"},
		{"sync interval", func(c *configtypes.MapBrokerCache) { c.SyncInterval = -1 }, "sync_interval"},
		{"sync concurrency", func(c *configtypes.MapBrokerCache) { c.SyncConcurrency = -1 }, "sync_concurrency"},
		{"sync batch size", func(c *configtypes.MapBrokerCache) { c.SyncBatchSize = -1 }, "sync_batch_size"},
		{"load timeout", func(c *configtypes.MapBrokerCache) { c.LoadTimeout = -1 }, "load_timeout"},
		{"stream limit", func(c *configtypes.MapBrokerCache) { c.StreamSize = -1 }, "stream_size"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cache := configtypes.MapBrokerCache{Enabled: true}
			tt.change(&cache)
			for _, named := range []bool{false, true} {
				if named {
					cfg.MapBroker.Cache = configtypes.MapBrokerCache{}
					cfg.MapBrokers = configtypes.NamedMapBrokers{
						{Name: "cached", Enabled: true, MapBroker: configtypes.MapBroker{Type: "memory", Cache: cache}},
					}
				} else {
					cfg.MapBroker.Cache = cache
				}
				err := cfg.Validate()
				if tt.want == "" {
					require.NoError(t, err, "named map broker: %v", named)
					continue
				}
				require.ErrorContains(t, err, tt.want, "named map broker: %v", named)
			}
		})
	}
}

func TestMapFullStateValidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Config)
		want   string
	}{
		{"missing cache", func(c *Config) { c.MapBroker.Cache.Enabled = false }, "selected map broker cache"},
		{"non-map source", func(c *Config) { c.Channel.Namespaces[0].SubscriptionType = "stream" }, "requires a map subscription type"},
		{"negative tick", func(c *Config) { c.Channel.Namespaces[0].Map.FullStateTickInterval = -1 }, "tick_interval"},
		{"target missing", func(c *Config) { c.Channel.Namespaces[0].Map.FullStateChannelPrefix = "other:" }, "allowing Fossil deltas"},
		{"target lacks Fossil", func(c *Config) { c.Channel.Namespaces[1].AllowedDeltaTypes = nil }, "allowing Fossil deltas"},
		{"target is a map", func(c *Config) {
			c.Channel.Namespaces[1].SubscriptionType = "map"
			c.Channel.Namespaces[1].Map.Mode = "persistent"
		}, "allowing Fossil deltas"},
		{"duplicate prefix", func(c *Config) {
			c.Channel.WithoutNamespace = c.Channel.Namespaces[0].ChannelOptions
		}, "overlap"},
		{"nested prefix", func(c *Config) {
			c.Channel.WithoutNamespace = c.Channel.Namespaces[0].ChannelOptions
			c.Channel.WithoutNamespace.Map.FullStateChannelPrefix += "nested:"
		}, "overlap"},
		{"default source", func(c *Config) {
			c.Channel.WithoutNamespace = c.Channel.Namespaces[0].ChannelOptions
			c.Channel.Namespaces = c.Channel.Namespaces[1:]
		}, ""},
		{"default target", func(c *Config) {
			c.Channel.WithoutNamespace = c.Channel.Namespaces[1].ChannelOptions
			c.Channel.Namespaces[0].Map.FullStateChannelPrefix = ":"
		}, ""},
		{"named source", func(c *Config) {
			c.MapBroker.Cache.Enabled = false
			c.MapBrokers = configtypes.NamedMapBrokers{
				{Name: "cached", Enabled: true, MapBroker: configtypes.MapBroker{Type: "memory", Cache: configtypes.MapBrokerCache{Enabled: true}}},
			}
			c.Channel.Namespaces[0].Map.BrokerName = "cached"
		}, ""},
		{"named source without cache", func(c *Config) {
			c.MapBrokers = configtypes.NamedMapBrokers{
				{Name: "uncached", Enabled: true, MapBroker: configtypes.MapBroker{Type: "memory"}},
			}
			c.Channel.Namespaces[0].Map.BrokerName = "uncached"
		}, "selected map broker cache"},
		{"private target", func(c *Config) { c.Channel.Namespaces[0].Map.FullStateChannelPrefix = "$frames:" }, ""},
		{"implicit target namespace", func(c *Config) {
			c.Channel.Namespaces[0].Map.FullStateChannelPrefix = "snap_"
			c.Channel.Namespaces[1].Name = "snap_maps"
		}, ""},
		{"pattern source", func(c *Config) {
			c.Channel.Patterns = true
			c.Channel.Namespaces[0].Pattern = "/maps/:id"
		}, ""},
		{"pattern target resolved on subscribe", func(c *Config) {
			c.Channel.Patterns = true
			c.Channel.Namespaces[0].Pattern = "/maps/:id"
			c.Channel.Namespaces[0].Map.FullStateChannelPrefix = "/frames"
			c.Channel.Namespaces[1].Pattern = "/frames/maps/:id"
		}, ""},
		{"pattern target needs a compatible pattern", func(c *Config) {
			c.Channel.Patterns = true
			c.Channel.Namespaces[0].Pattern = "/maps/:id"
			c.Channel.Namespaces[0].Map.FullStateChannelPrefix = "/frames"
		}, "allowing Fossil deltas"},
		{"ambiguous target with default stream candidate", func(c *Config) {
			c.Channel.Patterns = true
			c.Channel.Namespaces[0].Pattern = "/maps/:id"
			c.Channel.Namespaces[0].Map.FullStateChannelPrefix = "frames"
			c.Channel.WithoutNamespace = c.Channel.Namespaces[1].ChannelOptions
			c.Channel.Namespaces = c.Channel.Namespaces[:1]
		}, ""},
		{"ambiguous target needs a compatible stream", func(c *Config) {
			c.Channel.Patterns = true
			c.Channel.Namespaces[0].Pattern = "/maps/:id"
			c.Channel.Namespaces[0].Map.FullStateChannelPrefix = "frames"
			c.Channel.Namespaces = c.Channel.Namespaces[:1]
		}, "allowing Fossil deltas"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.MapBroker.Cache.Enabled = true
			cfg.Channel.Namespaces = configtypes.ChannelNamespaces{
				{Name: "maps", ChannelOptions: configtypes.ChannelOptions{
					SubscriptionType: "map", Map: configtypes.MapConfig{Mode: "persistent", FullStateChannelPrefix: "frames:"},
				}},
				{Name: "frames", ChannelOptions: configtypes.ChannelOptions{AllowedDeltaTypes: []centrifuge.DeltaType{centrifuge.DeltaTypeFossil}}},
			}
			tt.change(&cfg)
			if tt.want == "" {
				require.NoError(t, cfg.Validate())
			} else {
				require.ErrorContains(t, cfg.Validate(), tt.want)
			}
		})
	}
}
