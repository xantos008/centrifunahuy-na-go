// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
)

func TestPerformanceConfigFiles(t *testing.T) {
	files := map[string]string{
		"json": `{"singleflight":{"enabled":true},"channel":{"without_namespace":{"shared_position_sync":true},"namespaces":[{"name":"feed","shared_position_sync":true},{"name":"plain"}]}}`,
		"yaml": `singleflight:
  enabled: true
channel:
  without_namespace:
    shared_position_sync: true
  namespaces:
    - name: feed
      shared_position_sync: true
    - name: plain
`,
		"toml": `[singleflight]
enabled = true
[channel.without_namespace]
shared_position_sync = true
[[channel.namespaces]]
name = "feed"
shared_position_sync = true
[[channel.namespaces]]
name = "plain"
`,
	}
	defaults := DefaultConfig()
	require.False(t, defaults.Singleflight.Enabled)
	require.False(t, defaults.Channel.WithoutNamespace.SharedPositionSync)
	for extension, body := range files {
		t.Run(extension, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config."+extension)
			require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			cfg, meta := getConfig(t, path)
			require.Empty(t, meta.UnknownKeys)
			require.NoError(t, cfg.Validate())
			require.True(t, cfg.Singleflight.Enabled)
			container, err := NewContainer(cfg)
			require.NoError(t, err)
			for channel, enabled := range map[string]bool{"default": true, "feed:room": true, "$feed:room": true, "plain:room": false} {
				opts, ok, err := container.ChannelOptionsRef(channel)
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, enabled, opts.SharedPositionSync, channel)
			}
		})
	}
}

func TestPerformanceConfigEnvironment(t *testing.T) {
	for _, mode := range []brand.Mode{brand.ModeDefault, brand.ModeCentrifugo} {
		t.Run(mode.String(), func(t *testing.T) {
			previous := brand.Current()
			brand.Set(mode)
			t.Cleanup(func() { brand.Set(previous) })
			t.Setenv(brand.EnvVar("SINGLEFLIGHT_ENABLED"), "false")
			t.Setenv(brand.EnvVar("CHANNEL_WITHOUT_NAMESPACE_SHARED_POSITION_SYNC"), "true")
			t.Setenv(brand.EnvVar("CHANNEL_NAMESPACES_FEED_SHARED_POSITION_SYNC"), "true")
			path := filepath.Join(t.TempDir(), "config.json")
			require.NoError(t, os.WriteFile(path, []byte(`{"singleflight":{"enabled":true},"channel":{"namespaces":[{"name":"feed"}]}}`), 0o600))
			cfg, meta := getConfig(t, path)
			require.Empty(t, meta.UnknownKeys)
			require.Empty(t, meta.UnknownEnvs)
			require.NoError(t, cfg.Validate())
			require.False(t, cfg.Singleflight.Enabled)
			require.True(t, cfg.Channel.WithoutNamespace.SharedPositionSync)
			require.Len(t, cfg.Channel.Namespaces, 1)
			require.True(t, cfg.Channel.Namespaces[0].SharedPositionSync)
		})
	}
}
