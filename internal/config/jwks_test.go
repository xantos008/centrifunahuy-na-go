// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/stretchr/testify/require"
)

const jwksProviderJSON = `[{"name":"identity","enabled":true,"endpoint":"https://example.test/keys","issuer":"test-issuer","audience":"example-app","tls":{"enabled":true,"server_name":"example.test"},"meta_from_claim":[{"key":"role","value":"profile.role"}],"labels_from_claim":[{"key":"region","value":"profile.region"}]}]`

func expectedJWKSConfig() configtypes.JWKSConfig {
	return configtypes.JWKSConfig{
		Enabled: true,
		Providers: configtypes.JWKSProviders{{
			Name:            "identity",
			Enabled:         true,
			Endpoint:        "https://example.test/keys",
			Issuer:          "test-issuer",
			Audience:        "example-app",
			TLS:             configtypes.TLSConfig{Enabled: true, ServerName: "example.test"},
			MetaFromClaim:   configtypes.StringKeyValues{{Key: "role", Value: "profile.role"}},
			LabelsFromClaim: configtypes.StringKeyValues{{Key: "region", Value: "profile.region"}},
		}},
	}
}

func TestConfigJWKSFiles(t *testing.T) {
	tests := []struct {
		extension string
		body      string
	}{
		{"json", `{"client":{"token":{"jwks_block_private_ips":true,"jwks":{"enabled":true,"providers":` + jwksProviderJSON + `}}}}`},
		{"yaml", `client:
  token:
    jwks_block_private_ips: true
    jwks:
      enabled: true
      providers:
        - name: identity
          enabled: true
          endpoint: https://example.test/keys
          issuer: test-issuer
          audience: example-app
          tls:
            enabled: true
            server_name: example.test
          meta_from_claim:
            - key: role
              value: profile.role
          labels_from_claim:
            - key: region
              value: profile.region
`},
		{"toml", `[client.token]
jwks_block_private_ips = true

[client.token.jwks]
enabled = true

[[client.token.jwks.providers]]
name = "identity"
enabled = true
endpoint = "https://example.test/keys"
issuer = "test-issuer"
audience = "example-app"

[client.token.jwks.providers.tls]
enabled = true
server_name = "example.test"

[[client.token.jwks.providers.meta_from_claim]]
key = "role"
value = "profile.role"

[[client.token.jwks.providers.labels_from_claim]]
key = "region"
value = "profile.region"
`},
	}
	for _, tt := range tests {
		t.Run(tt.extension, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config."+tt.extension)
			require.NoError(t, os.WriteFile(path, []byte(tt.body), 0o600))
			conf, meta := getConfig(t, path)
			require.Empty(t, meta.UnknownKeys)
			require.Equal(t, expectedJWKSConfig(), conf.Client.Token.JWKS)
			require.True(t, conf.Client.Token.JWKSBlockPrivateIPs)
			require.False(t, conf.Client.SubscriptionToken.JWKSBlockPrivateIPs)
			require.NoError(t, conf.Validate())
		})
	}
}

func TestConfigJWKSEnv(t *testing.T) {
	for _, option := range []struct {
		mode   brand.Mode
		prefix string
	}{
		{brand.ModeDefault, "CEDRAZEKA_CLIENT_"},
		{brand.ModeCentrifugo, "CENTRIFUGO_CLIENT_"},
	} {
		t.Run(option.prefix, func(t *testing.T) {
			mode := brand.Current()
			brand.Set(option.mode)
			t.Cleanup(func() { brand.Set(mode) })

			t.Setenv(option.prefix+"TOKEN_JWKS_ENABLED", "true")
			regionPath := brand.EnvVar("VAR_REGION_PATH")
			t.Setenv(regionPath, "profile.region")
			t.Setenv(option.prefix+"TOKEN_JWKS_PROVIDERS", strings.Replace(jwksProviderJSON, "profile.region", "${"+regionPath+"}", 1))
			t.Setenv(option.prefix+"SUBSCRIPTION_TOKEN_ENABLED", "true")
			t.Setenv(option.prefix+"SUBSCRIPTION_TOKEN_JWKS_BLOCK_PRIVATE_IPS", "true")
			t.Setenv(option.prefix+"SUBSCRIPTION_TOKEN_JWKS_ENABLED", "true")
			t.Setenv(option.prefix+"SUBSCRIPTION_TOKEN_JWKS_PROVIDERS", `[{"name":"subscriptions","enabled":true,"endpoint":"https://subscriptions.test/keys","issuer":"sub-issuer"}]`)
			conf, meta := getConfig(t, "")
			require.Empty(t, meta.UnknownEnvs)
			require.Equal(t, expectedJWKSConfig(), conf.Client.Token.JWKS)
			require.False(t, conf.Client.Token.JWKSBlockPrivateIPs)
			require.True(t, conf.Client.SubscriptionToken.Enabled)
			require.True(t, conf.Client.SubscriptionToken.JWKS.Enabled)
			require.True(t, conf.Client.SubscriptionToken.JWKSBlockPrivateIPs)
			require.Equal(t, configtypes.JWKSProviders{{
				Name: "subscriptions", Enabled: true, Endpoint: "https://subscriptions.test/keys", Issuer: "sub-issuer",
			}}, conf.Client.SubscriptionToken.JWKS.Providers)
			require.NoError(t, conf.Validate())
		})
	}
	t.Run("parse error redaction", func(t *testing.T) {
		env := brand.EnvVar("CLIENT_TOKEN_JWKS_PROVIDERS")
		t.Setenv(env, `[{"tls":{"key_pem":"sensitive TLS key"},"enabled":"invalid"}]`)
		_, _, err := GetConfig(nil, "")
		require.ErrorContains(t, err, env)
		require.NotContains(t, err.Error(), "sensitive TLS key")
	})
}

func TestConfigJWKSValidation(t *testing.T) {
	conf, _ := getConfig(t, "")
	provider := configtypes.JWKSProvider{
		Name: "identity", Enabled: true, Endpoint: "https://example.test/keys", Issuer: "test-issuer", Audience: "first-app",
	}
	tests := []struct {
		name   string
		change func(*configtypes.JWKSProvider)
		want   string
	}{
		{"same issuer different audiences", func(p *configtypes.JWKSProvider) { p.Audience = "second-app" }, ""},
		{"same audience different issuers", func(p *configtypes.JWKSProvider) { p.Issuer = "another-issuer" }, ""},
		{"disabled route", func(p *configtypes.JWKSProvider) { p.Enabled = false }, ""},
		{"duplicate name", func(p *configtypes.JWKSProvider) { p.Name = "identity" }, "providers[1].name"},
		{"invalid name", func(p *configtypes.JWKSProvider) { p.Name = "-x" }, "providers[1].name"},
		{"short name", func(p *configtypes.JWKSProvider) { p.Name = "x" }, "providers[1].name"},
		{"duplicate issuer and audience", func(p *configtypes.JWKSProvider) {}, "duplicates an enabled provider's issuer and audience"},
		{"shared issuer with no audience", func(p *configtypes.JWKSProvider) { p.Audience = "" }, "audience must be set"},
		{"empty issuer", func(p *configtypes.JWKSProvider) { p.Issuer = "" }, "providers[1].issuer"},
		{"empty endpoint", func(p *configtypes.JWKSProvider) { p.Endpoint = "" }, "providers[1].endpoint"},
		{"bad mapping key", func(p *configtypes.JWKSProvider) {
			p.MetaFromClaim = configtypes.StringKeyValues{{Key: "invalid.key", Value: "profile.region"}}
		}, "providers[1].meta_from_claim[0].key"},
		{"bad mapping path", func(p *configtypes.JWKSProvider) {
			p.LabelsFromClaim = configtypes.StringKeyValues{{Key: "region", Value: "profile.#"}}
		}, "providers[1].labels_from_claim[0].value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			second := provider
			second.Name = "second"
			tt.change(&second)
			conf.Client.Token.JWKS = configtypes.JWKSConfig{Enabled: true, Providers: configtypes.JWKSProviders{provider, second}}
			if tt.want != "" {
				require.ErrorContains(t, conf.Validate(), tt.want)
			} else {
				require.NoError(t, conf.Validate())
			}
		})
	}

	t.Run("fixed endpoint validation", func(t *testing.T) {
		for _, endpoint := range []string{
			"http://example.test/keys",
			"file:///keys",
			"/keys",
			"https:///keys",
			"https://:443/keys",
			"https://user:password@example.test/keys",
			"https://example.test/keys#fragment",
			"https://example.test/keys#",
			"https://{{issuer}}/keys",
			"https://example.test/{{issuer}}/keys",
			"https://example.test/keys?issuer={{issuer}}",
		} {
			cfg := conf
			cfg.Client.Token.JWKS = expectedJWKSConfig()
			cfg.Client.Token.JWKS.Providers[0].Endpoint = endpoint
			require.ErrorContains(t, cfg.Validate(), "client.token.jwks.providers[0].endpoint", "endpoint %q", endpoint)
		}
	})

	t.Run("empty providers", func(t *testing.T) {
		conf.Client.Token.JWKS = configtypes.JWKSConfig{Enabled: true}
		require.NoError(t, conf.Validate())
	})
	t.Run("legacy endpoint conflict", func(t *testing.T) {
		cfg := conf
		cfg.Client.Token.JWKSPublicEndpoint = "https://example.test/legacy"
		require.ErrorContains(t, cfg.Validate(), "client.token.jwks.enabled and client.token.jwks_public_endpoint are mutually exclusive")
		cfg.Client.Token.JWKS = configtypes.JWKSConfig{Providers: configtypes.JWKSProviders{{Name: "-"}}}
		require.NoError(t, cfg.Validate())
	})
	t.Run("separate subscription mappings", func(t *testing.T) {
		cfg := conf
		cfg.Client.SubscriptionToken.Enabled = true
		cfg.Client.SubscriptionToken.JWKS = expectedJWKSConfig()
		require.ErrorContains(t, cfg.Validate(), "client.subscription_token.jwks.providers[0].meta_from_claim")
		cfg.Client.SubscriptionToken.JWKS.Providers[0].MetaFromClaim = nil
		require.ErrorContains(t, cfg.Validate(), "client.subscription_token.jwks.providers[0].labels_from_claim")
		cfg.Client.SubscriptionToken.JWKS.Providers[0].LabelsFromClaim = nil
		require.NoError(t, cfg.Validate())
	})
}
