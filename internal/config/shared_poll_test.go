// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestSharedPollExperimentalConfigFiles(t *testing.T) {
	tests := []struct {
		format string
		body   string
	}{
		{"json", `{
			"shared_poll": {
				"hmac_secret_key": "test-key",
				"notification": {"enabled": true, "redis": {"address": "redis://redis:6379", "prefix": "test:"},
					"batch_max_size": 5, "batch_max_delay": "50ms"}
			},
			"channel": {
				"patterns": true,
				"proxy": {"shared_poll_refresh": {"endpoint": "http://localhost:3001/refresh"}},
				"without_namespace": {"subscription_type": "shared_poll"},
				"namespaces": [{
					"name": "updates",
					"pattern": "/updates/:id",
					"subscription_type": "shared_poll",
					"allowed_delta_types": ["fossil"],
					"shared_poll": {"mode": "versioned", "keep_latest_data": true, "backpressure_max_interval": "12s",
					  "notification": {"batch_max_size": 0, "batch_max_delay": "0s"}}
				}]
			}
		}`},
		{"yaml", `shared_poll:
  hmac_secret_key: test-key
  notification:
    enabled: true
    redis:
      address: redis://redis:6379
      prefix: "test:"
    batch_max_size: 5
    batch_max_delay: 50ms
channel:
  patterns: true
  proxy:
    shared_poll_refresh:
      endpoint: http://localhost:3001/refresh
  without_namespace:
    subscription_type: shared_poll
  namespaces:
    - name: updates
      pattern: /updates/:id
      subscription_type: shared_poll
      allowed_delta_types: [fossil]
      shared_poll:
        mode: versioned
        keep_latest_data: true
        backpressure_max_interval: 12s
        notification:
          batch_max_size: 0
          batch_max_delay: 0s
`},
		{"toml", `[shared_poll]
hmac_secret_key = "test-key"
[shared_poll.notification]
enabled = true
batch_max_size = 5
batch_max_delay = "50ms"
[shared_poll.notification.redis]
address = "redis://redis:6379"
prefix = "test:"
[channel]
patterns = true
[channel.proxy.shared_poll_refresh]
endpoint = "http://localhost:3001/refresh"
[channel.without_namespace]
subscription_type = "shared_poll"
[[channel.namespaces]]
name = "updates"
pattern = "/updates/:id"
subscription_type = "shared_poll"
allowed_delta_types = ["fossil"]
[channel.namespaces.shared_poll]
mode = "versioned"
keep_latest_data = true
backpressure_max_interval = "12s"
[channel.namespaces.shared_poll.notification]
batch_max_size = 0
batch_max_delay = "0s"
`},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config."+tt.format)
			require.NoError(t, os.WriteFile(path, []byte(tt.body), 0600))
			cfg, meta := getConfig(t, path)
			require.Empty(t, meta.UnknownKeys)
			require.Empty(t, meta.UnknownEnvs)
			require.True(t, cfg.SharedPoll.Notification.Enabled)
			require.Equal(t, "redis", cfg.SharedPoll.Notification.Type)
			require.Equal(t, "shared_poll_notify", cfg.SharedPoll.Notification.Channel)
			require.Equal(t, []string{"redis://redis:6379"}, cfg.SharedPoll.Notification.Redis.Address)
			require.Equal(t, "test:", cfg.SharedPoll.Notification.Redis.Prefix)
			require.Nil(t, cfg.Channel.WithoutNamespace.SharedPoll.Notification.BatchMaxSize)
			require.Nil(t, cfg.Channel.WithoutNamespace.SharedPoll.Notification.BatchMaxDelay)

			container, err := NewContainer(cfg)
			require.NoError(t, err)
			plain, ok, err := container.ChannelOptionsRef("feed")
			require.NoError(t, err)
			require.True(t, ok)
			require.False(t, plain.SharedPoll.KeepLatestData)
			require.Zero(t, plain.SharedPoll.BackpressureMaxInterval)
			require.Equal(t, 5, *plain.SharedPoll.Notification.BatchMaxSize)
			require.Equal(t, 50*time.Millisecond, plain.SharedPoll.Notification.BatchMaxDelay.ToDuration())

			pattern, ok, err := container.ChannelOptionsRef("/updates/42")
			require.NoError(t, err)
			require.True(t, ok)
			require.True(t, pattern.SharedPoll.KeepLatestData)
			require.Equal(t, 12*time.Second, pattern.SharedPoll.BackpressureMaxInterval.ToDuration())
			require.Zero(t, *pattern.SharedPoll.Notification.BatchMaxSize)
			require.Zero(t, pattern.SharedPoll.Notification.BatchMaxDelay.ToDuration())
		})
	}
}

func TestSharedPollExperimentalConfigEnv(t *testing.T) {
	t.Setenv(brand.EnvVar("SHARED_POLL_NOTIFICATION_BATCH_MAX_SIZE"), "5")
	t.Setenv(brand.EnvVar("SHARED_POLL_NOTIFICATION_BATCH_MAX_DELAY"), "50ms")
	t.Setenv(brand.EnvVar("CHANNEL_WITHOUT_NAMESPACE_SHARED_POLL_NOTIFICATION_BATCH_MAX_SIZE"), "0")
	t.Setenv(brand.EnvVar("CHANNEL_NAMESPACES_UPDATES_SHARED_POLL_NOTIFICATION_BATCH_MAX_DELAY"), "0s")

	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"shared_poll": {"hmac_secret_key": "test-key"},
		"channel": {
			"proxy": {"shared_poll_refresh": {"endpoint": "http://localhost:3001/refresh"}},
			"without_namespace": {"subscription_type": "shared_poll"},
			"namespaces": [{"name": "updates", "subscription_type": "shared_poll"}]
		}
	}`), 0600))
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.Empty(t, meta.UnknownEnvs)
	container, err := NewContainer(cfg)
	require.NoError(t, err)
	plain, ok, err := container.ChannelOptionsRef("feed")
	require.NoError(t, err)
	require.True(t, ok)
	require.Zero(t, *plain.SharedPoll.Notification.BatchMaxSize)
	require.Equal(t, 50*time.Millisecond, plain.SharedPoll.Notification.BatchMaxDelay.ToDuration())
	named, ok, err := container.ChannelOptionsRef("updates:42")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 5, *named.SharedPoll.Notification.BatchMaxSize)
	require.Zero(t, named.SharedPoll.Notification.BatchMaxDelay.ToDuration())
}

func TestSharedPollExperimentalConfigValidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Config)
		err    string
	}{
		{"unknown backend", func(cfg *Config) { cfg.SharedPoll.Notification.Type = "memory" }, "notification.type"},
		{"wildcard subject", func(cfg *Config) { cfg.SharedPoll.Notification.Nats.Prefix = "*.updates." }, "literal NATS subject"},
		{"global batch size", func(cfg *Config) { cfg.SharedPoll.Notification.BatchMaxSize = -1 }, "notification.batch_max_size"},
		{"global batch delay", func(cfg *Config) { cfg.SharedPoll.Notification.BatchMaxDelay = -1 }, "notification.batch_max_delay"},
		{"namespace batch size", func(cfg *Config) {
			cfg.Channel.WithoutNamespace.SharedPoll.Notification.BatchMaxSize = new(-1)
		}, "notification.batch_max_size"},
		{"namespace batch delay", func(cfg *Config) {
			cfg.Channel.WithoutNamespace.SharedPoll.Notification.BatchMaxDelay = new(configtypes.Duration(-time.Second))
		}, "notification.batch_max_delay"},
		{"negative backpressure interval", func(cfg *Config) {
			cfg.Channel.WithoutNamespace.SharedPoll.BackpressureMaxInterval = -1
		}, "backpressure_max_interval cannot be negative"},
		{"cap below default interval", func(cfg *Config) {
			cfg.Channel.WithoutNamespace.SharedPoll.BackpressureMaxInterval = configtypes.Duration(time.Second)
		}, "backpressure_max_interval cannot be below"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultConfig(t)
			cfg.SharedPoll.HMACSecretKey = "test-key"
			cfg.SharedPoll.Notification.Enabled = true
			cfg.SharedPoll.Notification.Type = "nats"
			cfg.Channel.Proxy.SharedPollRefresh = sharedPollDefaultProxy()
			cfg.Channel.WithoutNamespace.SubscriptionType = "shared_poll"
			require.NoError(t, cfg.Validate())
			tt.change(&cfg)
			require.ErrorContains(t, cfg.Validate(), tt.err)
		})
	}
}
