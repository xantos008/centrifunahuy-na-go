// Modified by the Cedrazeka authors, 2026. See NOTICE.

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/stretchr/testify/require"
)

func getConfig(t *testing.T, configFile string) (Config, Meta) {
	t.Helper()
	conf, meta, err := GetConfig(nil, configFile)
	require.NoError(t, err)
	return conf, meta
}

func checkConfig(t *testing.T, conf Config) {
	t.Helper()
	require.NotNil(t, conf)
	require.True(t, conf.HTTP.TLS.Enabled)
	require.NotZero(t, conf.HTTP.TLS.ServerCAPem)
	_, err := conf.HTTP.TLS.ToGoTLSConfig("test")
	require.NoError(t, err)
	require.Equal(t, "https://example.com/jwks", conf.Client.Token.JWKSPublicEndpoint)
	require.Len(t, conf.Client.AllowedOrigins, 1)
	require.Equal(t, "http://localhost:3000", conf.Client.AllowedOrigins[0])
	require.Len(t, conf.Channel.Namespaces, 2)
	require.Len(t, conf.Consumers, 1)
	require.Equal(t, "kafka", conf.Consumers[0].Type)
	require.Equal(t, "ppp", conf.Proxies[0].Name)
	require.Equal(t, configtypes.Duration(time.Second), conf.Proxies[0].Timeout)
	require.Equal(t, true, conf.Consumers[0].Kafka.TLS.Enabled)
	require.Equal(t, configtypes.Duration(2*time.Second), conf.WebSocket.WriteTimeout)
	require.Equal(t, "redis", conf.Engine.Type)
	require.Equal(t, 30*time.Second, time.Duration(conf.Engine.Redis.PresenceTTL))
	require.Equal(t, []string{"redis:6379"}, conf.Engine.Redis.Address)
	require.Equal(t, configtypes.MapStringString(map[string]string{"x": "y"}), conf.Client.Proxy.Connect.HTTP.StaticHeaders)
	require.Equal(t, configtypes.MapStringString(map[string]string{"X": "y"}), conf.Client.Proxy.Refresh.HTTP.StaticHeaders)
}

func TestConfigJSON(t *testing.T) {
	conf, meta := getConfig(t, "testdata/config.json")
	checkConfig(t, conf)
	t.Log("unknown keys", meta.UnknownKeys)
	t.Log("unknown keys", meta.UnknownEnvs)
	require.Len(t, meta.UnknownKeys, 0)
	require.Len(t, meta.UnknownEnvs, 0)
}

func TestConfigYAML(t *testing.T) {
	conf, _ := getConfig(t, "testdata/config.yaml")
	checkConfig(t, conf)
}

func TestConfigTOML(t *testing.T) {
	conf, _ := getConfig(t, "testdata/config.toml")
	checkConfig(t, conf)
}

func TestConfigBatchPeriodicEvents(t *testing.T) {
	conf, _ := getConfig(t, "")
	require.False(t, conf.Client.BatchPeriodicEvents)

	for _, fixture := range []struct {
		extension string
		body      string
	}{
		{"json", `{"client":{"batch_periodic_events":true}}`},
		{"yaml", "client:\n  batch_periodic_events: true\n"},
		{"toml", "[client]\nbatch_periodic_events = true\n"},
	} {
		t.Run(fixture.extension, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config."+fixture.extension)
			require.NoError(t, os.WriteFile(path, []byte(fixture.body), 0o600))
			conf, meta := getConfig(t, path)
			require.Empty(t, meta.UnknownKeys)
			require.True(t, conf.Client.BatchPeriodicEvents)
		})
	}

	invalid := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(invalid, []byte(`{"client":{"batch_periodic_events":"invalid"}}`), 0o600))
	_, _, err := GetConfig(nil, invalid)
	require.ErrorContains(t, err, "client.batch_periodic_events")

	t.Setenv("CENTRIFUGO_CLIENT_BATCH_PERIODIC_EVENTS", "true")
	conf, meta := getConfig(t, "")
	require.Empty(t, meta.UnknownEnvs)
	require.True(t, conf.Client.BatchPeriodicEvents)
}

func TestConfigLabelLimitsFiles(t *testing.T) {
	tests := []struct {
		extension string
		body      string
	}{
		{"json", `{"client":{"label_limits":{"max_count":3,"max_key_bytes":24,"max_value_bytes":128}}}`},
		{"yaml", `client:
  label_limits:
    max_count: 3
    max_key_bytes: 24
    max_value_bytes: 128
`},
		{"toml", `[client.label_limits]
max_count = 3
max_key_bytes = 24
max_value_bytes = 128
`},
	}
	expected := configtypes.LabelLimits{MaxCount: 3, MaxKeyBytes: 24, MaxValueBytes: 128}
	for _, tt := range tests {
		t.Run(tt.extension, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config."+tt.extension)
			require.NoError(t, os.WriteFile(path, []byte(tt.body), 0o600))
			conf, meta := getConfig(t, path)
			require.Empty(t, meta.UnknownKeys)
			require.Equal(t, expected, conf.Client.LabelLimits)
			require.NoError(t, conf.Validate())
		})
	}
}

func TestConfigLabelLimitsEnv(t *testing.T) {
	t.Run("compatibility mode", func(t *testing.T) {
		t.Setenv("CENTRIFUGO_CLIENT_LABEL_LIMITS_MAX_COUNT", "3")
		t.Setenv("CENTRIFUGO_CLIENT_LABEL_LIMITS_MAX_KEY_BYTES", "24")
		t.Setenv("CENTRIFUGO_CLIENT_LABEL_LIMITS_MAX_VALUE_BYTES", "128")
		conf, meta := getConfig(t, "")
		require.Empty(t, meta.UnknownEnvs)
		require.Equal(t, configtypes.LabelLimits{MaxCount: 3, MaxKeyBytes: 24, MaxValueBytes: 128}, conf.Client.LabelLimits)
		require.NoError(t, conf.Validate())
	})
	t.Run("default mode", func(t *testing.T) {
		mode := brand.Current()
		brand.Set(brand.ModeDefault)
		t.Cleanup(func() { brand.Set(mode) })

		t.Setenv("CEDRAZEKA_CLIENT_LABEL_LIMITS_MAX_COUNT", "3")
		t.Setenv("CEDRAZEKA_CLIENT_LABEL_LIMITS_MAX_KEY_BYTES", "24")
		t.Setenv("CEDRAZEKA_CLIENT_LABEL_LIMITS_MAX_VALUE_BYTES", "128")
		conf, meta := getConfig(t, "")
		require.Empty(t, meta.UnknownEnvs)
		require.Equal(t, configtypes.LabelLimits{MaxCount: 3, MaxKeyBytes: 24, MaxValueBytes: 128}, conf.Client.LabelLimits)
		require.NoError(t, conf.Validate())
	})
}

func TestConfigLabelLimitsValidation(t *testing.T) {
	conf, _ := getConfig(t, "")
	require.Zero(t, conf.Client.LabelLimits)
	require.NoError(t, conf.Validate())
	tests := []struct {
		field  string
		limits configtypes.LabelLimits
	}{
		{"max_count", configtypes.LabelLimits{MaxCount: -1}},
		{"max_key_bytes", configtypes.LabelLimits{MaxKeyBytes: -1}},
		{"max_value_bytes", configtypes.LabelLimits{MaxValueBytes: -1}},
	}
	for _, tt := range tests {
		t.Run(tt.field, func(t *testing.T) {
			invalid := conf
			invalid.Client.LabelLimits = tt.limits
			require.ErrorContains(t, invalid.Validate(), "client.label_limits."+tt.field+" must be non-negative")
		})
	}
}

func TestConfigClaimMappingFiles(t *testing.T) {
	tests := []struct {
		extension string
		body      string
	}{
		{"json", `{"client":{"token":{"labels_from_claim":[{"key":"Deployment_Region","value":"profile.region"}],"meta_from_claim":[{"key":"Access_Level","value":"permissions.level"}]}}}`},
		{"yaml", `client:
  token:
    labels_from_claim:
      - key: Deployment_Region
        value: profile.region
    meta_from_claim:
      - key: Access_Level
        value: permissions.level
`},
		{"toml", `[[client.token.labels_from_claim]]
key = "Deployment_Region"
value = "profile.region"

[[client.token.meta_from_claim]]
key = "Access_Level"
value = "permissions.level"
`},
	}

	for _, tt := range tests {
		t.Run(tt.extension, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config."+tt.extension)
			require.NoError(t, os.WriteFile(path, []byte(tt.body), 0o600))
			conf, meta := getConfig(t, path)
			require.Empty(t, meta.UnknownKeys)
			require.Equal(t, configtypes.StringKeyValues{
				{Key: "Deployment_Region", Value: "profile.region"},
			}, conf.Client.Token.LabelsFromClaim)
			require.Equal(t, configtypes.StringKeyValues{
				{Key: "Access_Level", Value: "permissions.level"},
			}, conf.Client.Token.MetaFromClaim)
			require.NoError(t, conf.Validate())
		})
	}
}

func TestConfigClaimMappingEnv(t *testing.T) {
	t.Run("compatibility mode", func(t *testing.T) {
		t.Setenv("CENTRIFUGO_CLIENT_TOKEN_LABELS_FROM_CLAIM", `[{"key":"Region_ID","value":"profile.region"}]`)
		t.Setenv("CENTRIFUGO_CLIENT_TOKEN_META_FROM_CLAIM", `[{"key":"Access_Level","value":"permissions.level"}]`)
		conf, meta := getConfig(t, "")
		require.NotContains(t, meta.UnknownEnvs, "CENTRIFUGO_CLIENT_TOKEN_LABELS_FROM_CLAIM")
		require.NotContains(t, meta.UnknownEnvs, "CENTRIFUGO_CLIENT_TOKEN_META_FROM_CLAIM")
		require.Equal(t, configtypes.StringKeyValues{
			{Key: "Region_ID", Value: "profile.region"},
		}, conf.Client.Token.LabelsFromClaim)
		require.Equal(t, configtypes.StringKeyValues{
			{Key: "Access_Level", Value: "permissions.level"},
		}, conf.Client.Token.MetaFromClaim)
		require.NoError(t, conf.Validate())
	})
	t.Run("default mode", func(t *testing.T) {
		mode := brand.Current()
		brand.Set(brand.ModeDefault)
		t.Cleanup(func() { brand.Set(mode) })

		t.Setenv("CEDRAZEKA_CLIENT_TOKEN_LABELS_FROM_CLAIM", `{"Region_ID":"profile.region"}`)
		t.Setenv("CEDRAZEKA_CLIENT_TOKEN_META_FROM_CLAIM", `{"Access_Level":"permissions.level"}`)
		conf, meta := getConfig(t, "")
		require.NotContains(t, meta.UnknownEnvs, "CEDRAZEKA_CLIENT_TOKEN_LABELS_FROM_CLAIM")
		require.NotContains(t, meta.UnknownEnvs, "CEDRAZEKA_CLIENT_TOKEN_META_FROM_CLAIM")
		require.Equal(t, configtypes.StringKeyValues{
			{Key: "Region_ID", Value: "profile.region"},
		}, conf.Client.Token.LabelsFromClaim)
		require.Equal(t, configtypes.StringKeyValues{
			{Key: "Access_Level", Value: "permissions.level"},
		}, conf.Client.Token.MetaFromClaim)
		require.NoError(t, conf.Validate())
	})
}

func TestConfigClaimMappingValidation(t *testing.T) {
	conf, _ := getConfig(t, "")
	tests := []struct {
		option  string
		mapping *configtypes.StringKeyValues
	}{
		{"labels_from_claim", &conf.Client.Token.LabelsFromClaim},
		{"meta_from_claim", &conf.Client.Token.MetaFromClaim},
	}
	for _, tt := range tests {
		t.Run(tt.option, func(t *testing.T) {
			t.Cleanup(func() { *tt.mapping = nil })
			for _, path := range []string{
				"profile.groups.0.name",
				`claims.identity\.provider`,
				`claims.\|\{\}\#\@\*\?\!\(\)\[\]`,
			} {
				*tt.mapping = configtypes.StringKeyValues{{Key: "_group0", Value: path}}
				require.NoError(t, conf.Validate(), "path %q", path)
			}

			for _, key := range []string{"", "1region", "Deployment.Region", "Region-ID", "区域"} {
				*tt.mapping = configtypes.StringKeyValues{{Key: key, Value: "profile.region"}}
				require.ErrorContains(t, conf.Validate(), "client.token."+tt.option+"[0].key", "key %q", key)
			}

			for _, path := range []string{
				"",
				"profile|region",
				"{profile,region}",
				"profile.#",
				"profile.@reverse",
				"profile.*",
				"profile.?",
				"!true",
				"profile.(region)",
				"profile[0]",
				`profile.\\*`,
			} {
				*tt.mapping = configtypes.StringKeyValues{{Key: "region", Value: path}}
				require.ErrorContains(t, conf.Validate(), "client.token."+tt.option+"[0].value", "path %q", path)
			}
		})
	}
}

func TestConfigSubscriptionTokenClaimMapping(t *testing.T) {
	tests := []struct {
		name        string
		config      string
		invalid     bool
		environment string
	}{
		{
			name:    "enabled",
			config:  `{"client":{"subscription_token":{"enabled":true,"labels_from_claim":[{"key":"region","value":"profile.region"}]}}}`,
			invalid: true,
		},
		{
			name:    "disabled",
			config:  `{"client":{"subscription_token":{"labels_from_claim":[{"key":"region","value":"profile.region"}]}}}`,
			invalid: true,
		},
		{
			name:   "empty mapping",
			config: `{"client":{"subscription_token":{"enabled":true,"labels_from_claim":[]}}}`,
		},
		{
			name:        "environment",
			config:      `{}`,
			invalid:     true,
			environment: `{"region":"profile.region"}`,
		},
	}
	for _, option := range []string{"labels_from_claim", "meta_from_claim"} {
		t.Run(option, func(t *testing.T) {
			env := "CENTRIFUGO_CLIENT_SUBSCRIPTION_TOKEN_" + strings.ToUpper(option)
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					t.Setenv(env, tt.environment)
					path := filepath.Join(t.TempDir(), "config.json")
					require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(tt.config, "labels_from_claim", option)), 0o600))
					conf, meta := getConfig(t, path)
					require.Empty(t, meta.UnknownKeys)
					require.NotContains(t, meta.UnknownEnvs, env)
					if tt.invalid {
						require.ErrorContains(t, conf.Validate(), "client.subscription_token."+option)
					} else {
						require.NoError(t, conf.Validate())
					}
				})
			}
		})
	}
}

func TestConfigEnvVars(t *testing.T) {
	// Set environment variables for the test.
	_ = os.Setenv("CENTRIFUGO_CLIENT_ALLOWED_ORIGINS", "* http://localhost:4000")
	_ = os.Setenv("CENTRIFUGO_CLIENT_TOKEN_JWKS_PUBLIC_ENDPOINT", "https://example.com/jwks/new")
	_ = os.Setenv("CENTRIFUGO_CONSUMERS_KAFKA_KAFKA_TLS_ENABLED", "false")
	_ = os.Setenv("CENTRIFUGO_UNKNOWN_ENV", "1")
	_ = os.Setenv("CENTRIFUGO_CHANNEL_NAMESPACES", `[{"name": "env"}]`)
	_ = os.Setenv("CENTRIFUGO_CLIENT_PROXY_CONNECT_HTTP_STATIC_HEADERS", `{"key": "value"}`)
	_ = os.Setenv("CENTRIFUGO_WEBSOCKET_WRITE_TIMEOUT", `300ms`)
	_ = os.Setenv("CENTRIFUGO_PROXIES", `[]`)
	_ = os.Setenv("CENTRIFUGO_ENABLE_UNRELEASED_FEATURES", ``)   // Empty options should be treated as unset.
	_ = os.Setenv("CENTRIFUGO_RPC_NAMESPACES", ``)               // Empty options should be treated as unset.
	_ = os.Setenv("CENTRIFUGO_CLIENT_PROXY_CONNECT_TIMEOUT", ``) // Empty unset value should inherit default.
	defer func() {
		_ = os.Unsetenv("CENTRIFUGO_CONSUMERS_KAFKA_KAFKA_TLS_ENABLED")
		_ = os.Unsetenv("CENTRIFUGO_UNKNOWN_ENV")
		_ = os.Unsetenv("CENTRIFUGO_CLIENT_ALLOWED_ORIGINS")
		_ = os.Unsetenv("CENTRIFUGO_CLIENT_TOKEN_JWKS_PUBLIC_ENDPOINT")
		_ = os.Unsetenv("CENTRIFUGO_CHANNEL_NAMESPACES")
		_ = os.Unsetenv("CENTRIFUGO_CLIENT_PROXY_CONNECT_HTTP_STATIC_HEADERS")
		_ = os.Unsetenv("CENTRIFUGO_WEBSOCKET_WRITE_TIMEOUT")
		_ = os.Unsetenv("CENTRIFUGO_PROXIES")
		_ = os.Unsetenv("CENTRIFUGO_ENABLE_UNRELEASED_FEATURES")
		_ = os.Unsetenv("CENTRIFUGO_RPC_NAMESPACES")
		_ = os.Unsetenv("CENTRIFUGO_CLIENT_PROXY_CONNECT_TIMEOUT")
	}()
	// Proceed with the test.
	conf, meta := getConfig(t, "testdata/config.json")
	require.Equal(t, "https://example.com/jwks/new", conf.Client.Token.JWKSPublicEndpoint)
	require.Equal(t, false, conf.Consumers[0].Kafka.TLS.Enabled)
	require.Equal(t, []string{"*", "http://localhost:4000"}, conf.Client.AllowedOrigins)
	require.Len(t, conf.Channel.Namespaces, 1)
	require.Equal(t, "env", conf.Channel.Namespaces[0].Name)
	require.Len(t, meta.UnknownEnvs, 1)
	require.Len(t, meta.UnknownKeys, 0)
	require.Contains(t, meta.UnknownEnvs, "CENTRIFUGO_UNKNOWN_ENV")
	require.Equal(t, configtypes.MapStringString(map[string]string{"key": "value"}), conf.Client.Proxy.Connect.HTTP.StaticHeaders)
	require.Equal(t, configtypes.Duration(300*time.Millisecond), conf.WebSocket.WriteTimeout)
	require.Equal(t, time.Second, time.Duration(conf.Client.Proxy.Connect.Timeout))
	require.Len(t, conf.RPC.Namespaces, 0)
	require.Len(t, conf.Proxies, 0)
}

func TestConfigEnvVarsNamedArray(t *testing.T) {
	_ = os.Setenv("CENTRIFUGO_RPC_NAMESPACES", `rpc1 rpc2`)
	_ = os.Setenv("CENTRIFUGO_RPC_NAMESPACES_RPC1_PROXY_ENABLED", `true`)
	_ = os.Setenv("CENTRIFUGO_RPC_NAMESPACES_RPC1_PROXY_NAME", `custom`)
	defer func() {
		_ = os.Unsetenv("CENTRIFUGO_RPC_NAMESPACES")
		_ = os.Unsetenv("CENTRIFUGO_RPC_NAMESPACES_RPC1_PROXY_ENABLED")
		_ = os.Unsetenv("CENTRIFUGO_RPC_NAMESPACES_RPC1_PROXY_NAME")
	}()
	conf, meta := getConfig(t, "testdata/config.json")
	require.Len(t, meta.UnknownEnvs, 0)
	require.Len(t, conf.RPC.Namespaces, 2)
	require.Equal(t, "rpc1", conf.RPC.Namespaces[0].Name)
	require.Equal(t, "rpc2", conf.RPC.Namespaces[1].Name)
	require.Equal(t, true, conf.RPC.Namespaces[0].ProxyEnabled)
	require.Equal(t, "custom", conf.RPC.Namespaces[0].ProxyName)
}

// TestIsKubernetesEnvVar validates the isKubernetesEnvVar function.
func TestIsKubernetesEnvVar(t *testing.T) {
	tests := []struct {
		envKey   string
		expected bool
	}{
		{"CENTRIFUGO_PORT_11000_TCP", true},
		{"CENTRIFUGO_SERVICE_", true},
		{"CENTRIFUGO_PORT_11000", true},
		{"CENTRIFUGO_SERVICE_22000", true},
		{"CENTRIFUGO_APP_PORT_", true},
		{"CENTRIFUGO_APP_SERVICE_", true},
		{"CENTRIFUGO_APP_SERVICE_PORT_INTERNAL", true},
		{"CENTRIFUGO_APP_PORT", true},
		{"CENTRIFUGO_P0E8NNPNYU_PORT_9000_TCP_PROTO", true},
		{"CENTRIFUGO_P0E8NNPNYU_PORT_11000_TCP_PORT", true},
		{"CENTRIFUGO_P0E8NNPNYU_PORT_11000_TCP", true},
		{"CENTRIFUGO_P0E8NNPNYU_SERVICE_PORT_EXTERNAL", true},
		{"CENTRIFUGO_P0E8NNPNYU_PORT_11000_TCP_ADDR", true},
		{"CENTRIFUGO_P0E8NNPNYU_SERVICE_HOST", true},
		{"CENTRIFUGO_P0E8NNPNYU_PORT", true},
		{"CENTRIFUGO_P0E8NNPNYU_SERVICE_PORT", true},
		{"CENTRIFUGO_P0E8NNPNYU_SERVICE_PORT_GRPC", true},

		{"FOO_CENTRIFUGO_PORT_", false},
		{"CENTRIFUGO__PORT_", false},
		{"CENTRIFUGO_INVALID_", false},
		{"CENTRIFUGO_APP", false},
		{"CENTRIFUGO_APP_INVALID_", false},
		{"centrifugo_port_", false},

		{"CENTRIFUGO_LOG_FILE", false},
	}

	for _, tt := range tests {
		t.Run(tt.envKey, func(t *testing.T) {
			result := isKubernetesEnvVar(tt.envKey)
			require.Equal(t, tt.expected, result, "Test failed for input: %s", tt.envKey)
		})
	}
}
