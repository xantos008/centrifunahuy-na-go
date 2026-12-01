// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/stretchr/testify/require"
)

func TestConfigAPIJWKSFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
  "http_api": {
    "key": "dev-api-key",
    "jwks": {
      "enabled": true,
      "endpoint": "https://identity.test/http/keys",
      "audience": "http-api",
      "issuer": "https://identity.test/http",
      "scope": "api:access",
      "tls": {"enabled": true, "server_name": "identity.test"},
      "block_private_ips": true
    }
  },
  "grpc_api": {
    "enabled": true,
    "key": "dev-api-key",
    "jwks": {
      "enabled": true,
      "endpoint": "https://identity.test/grpc/keys"
    }
  }
}`), 0o600))
	conf, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.Equal(t, configtypes.APIJWKSConfig{
		Enabled: true, Endpoint: "https://identity.test/http/keys", Audience: "http-api", Issuer: "https://identity.test/http",
		Scope: "api:access", TLS: configtypes.TLSConfig{Enabled: true, ServerName: "identity.test"}, BlockPrivateIPs: true,
	}, conf.HttpAPI.JWKS)
	require.Equal(t, configtypes.APIJWKSConfig{Enabled: true, Endpoint: "https://identity.test/grpc/keys"}, conf.GrpcAPI.JWKS)
	require.NoError(t, conf.Validate())
}

func TestConfigAPIJWKSEnv(t *testing.T) {
	for _, option := range []struct {
		mode   brand.Mode
		prefix string
	}{
		{brand.ModeDefault, "CEDRAZEKA_"},
		{brand.ModeCentrifugo, "CENTRIFUGO_"},
	} {
		t.Run(option.prefix, func(t *testing.T) {
			mode := brand.Current()
			brand.Set(option.mode)
			t.Cleanup(func() { brand.Set(mode) })

			for _, api := range []string{"HTTP_API_JWKS_", "GRPC_API_JWKS_"} {
				prefix := option.prefix + api
				t.Setenv(prefix+"ENABLED", "true")
				t.Setenv(prefix+"ENDPOINT", "https://identity.test/keys")
				t.Setenv(prefix+"AUDIENCE", "server-api")
				t.Setenv(prefix+"ISSUER", "https://identity.test")
				t.Setenv(prefix+"SCOPE", "api:access")
				t.Setenv(prefix+"TLS_ENABLED", "true")
				t.Setenv(prefix+"TLS_SERVER_NAME", "identity.test")
				t.Setenv(prefix+"BLOCK_PRIVATE_IPS", "true")
			}
			conf, meta := getConfig(t, "")
			require.Empty(t, meta.UnknownEnvs)
			expected := configtypes.APIJWKSConfig{
				Enabled: true, Endpoint: "https://identity.test/keys", Audience: "server-api", Issuer: "https://identity.test",
				Scope: "api:access", TLS: configtypes.TLSConfig{Enabled: true, ServerName: "identity.test"}, BlockPrivateIPs: true,
			}
			require.Equal(t, expected, conf.HttpAPI.JWKS)
			require.Equal(t, expected, conf.GrpcAPI.JWKS)
			require.NoError(t, conf.Validate())
		})
	}
}

func TestConfigAPIJWKSValidation(t *testing.T) {
	conf, _ := getConfig(t, "")
	require.Zero(t, conf.HttpAPI.JWKS)
	require.Zero(t, conf.GrpcAPI.JWKS)
	require.NoError(t, conf.Validate())

	t.Run("requires a fixed HTTPS endpoint when enabled", func(t *testing.T) {
		for _, endpoint := range []string{
			"", "http://identity.test/keys", "/keys", "https://identity.test/keys#fragment",
			"https://username:password@identity.test/keys", "https://identity.test/{{issuer}}/keys",
		} {
			cfg := conf
			cfg.HttpAPI.JWKS = configtypes.APIJWKSConfig{Enabled: true, Endpoint: endpoint}
			require.ErrorContains(t, cfg.Validate(), "http_api.jwks.endpoint", "endpoint %q", endpoint)
			cfg.GrpcAPI.JWKS = cfg.HttpAPI.JWKS
			cfg.HttpAPI.JWKS.Enabled = false
			require.ErrorContains(t, cfg.Validate(), "grpc_api.jwks.endpoint", "endpoint %q", endpoint)
			cfg.GrpcAPI.JWKS.Enabled = false
			require.NoError(t, cfg.Validate())
		}
	})

	t.Run("insecure HTTP API conflicts with JWT authentication", func(t *testing.T) {
		cfg := conf
		cfg.HttpAPI.Insecure = true
		cfg.HttpAPI.JWKS = configtypes.APIJWKSConfig{Enabled: true, Endpoint: "https://identity.test/keys"}
		require.ErrorContains(t, cfg.Validate(), "http_api.insecure and http_api.jwks.enabled are mutually exclusive")
		cfg.HttpAPI.JWKS.Enabled = false
		cfg.GrpcAPI.JWKS = configtypes.APIJWKSConfig{Enabled: true, Endpoint: "https://identity.test/keys"}
		require.NoError(t, cfg.Validate())
	})
}
