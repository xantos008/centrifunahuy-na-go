// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFastHTTPProxyConfiguration(t *testing.T) {
	const env = "CENTRIFUGO_CLIENT_PROXY_CONNECT_HTTP_USE_FAST_CLIENT"
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"client": {"proxy": {"connect": {
			"enabled": true,
			"endpoint": "https://example.com/connect"
		}}},
		"proxies": [
			{"name": "fast", "endpoint": "https://example.com/fast", "http": {"use_fast_client": true}},
			{"name": "standard", "endpoint": "https://example.com/standard"}
		]
	}`), 0o600))
	t.Setenv(env, "")
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.NoError(t, cfg.Validate())
	require.False(t, cfg.Client.Proxy.Connect.HTTP.UseFastClient)
	require.True(t, cfg.Proxies[0].HTTP.UseFastClient)
	require.False(t, cfg.Proxies[1].HTTP.UseFastClient)

	t.Setenv(env, "true")
	cfg, meta = getConfig(t, path)
	require.NotContains(t, meta.UnknownEnvs, env)
	require.True(t, cfg.Client.Proxy.Connect.HTTP.UseFastClient)
}
