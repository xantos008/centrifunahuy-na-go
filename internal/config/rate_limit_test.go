// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestConfigRateLimitRoundTrip(t *testing.T) {
	cfg, _ := getConfig(t, "")
	limits := &cfg.Client.RateLimit
	limits.ClientCommand.Enabled = true
	limits.ClientCommand.DryRun = true
	limits.ClientCommand.Default = configtypes.RateLimitPolicy{Enabled: true, Buckets: []configtypes.RateLimitBucket{
		{Interval: configtypes.Duration(time.Second), Rate: 3},
		{Interval: configtypes.Duration(time.Hour), Rate: 6},
	}}
	limits.ClientCommand.Publish.NamespaceOverrides = []configtypes.RateLimitNamespaceOverride{
		{NamespaceName: "chat", RateLimitPolicy: limits.ClientCommand.Default},
	}
	limits.UserCommand.Connect = limits.ClientCommand.Default
	limits.UserCommand.RPC.MethodOverride = configtypes.RateLimitLegacyRPCOverrides{
		"billing.getData": limits.ClientCommand.Default,
		"billing.getdata": {},
	}
	limits.RedisUserCommand.Enabled = true
	limits.RedisUserCommand.Redis.ReuseFromEngine = true
	limits.RedisUserCommand.RPC.MethodOverrides = []configtypes.RateLimitRPCOverride{
		{Method: "billing.getData", RateLimitPolicy: limits.ClientCommand.Default},
	}
	limits.ClientError.Enabled = true
	limits.ClientError.Total = limits.ClientCommand.Default
	cfg.Engine.Type = "redis"
	cfg.Engine.Redis.Address = []string{"redis-a:6379", "redis-b:6379"}

	for _, format := range []struct {
		ext     string
		marshal func(any) ([]byte, error)
	}{
		{"json", json.Marshal}, {"yaml", yaml.Marshal}, {"toml", toml.Marshal},
	} {
		t.Run(format.ext, func(t *testing.T) {
			body, err := format.marshal(cfg)
			require.NoError(t, err)
			path := filepath.Join(t.TempDir(), "config."+format.ext)
			require.NoError(t, os.WriteFile(path, body, 0o600))
			got, meta := getConfig(t, path)
			require.Empty(t, meta.UnknownKeys)
			require.Equal(t, []string{"client.rate_limit.user_command.rpc.method_override is deprecated; use method_overrides"}, meta.DeprecationWarnings)
			require.NoError(t, got.Validate())
			redis := &got.Client.RateLimit.RedisUserCommand.Redis
			require.Empty(t, redis.ClusterAddress)
			require.Empty(t, redis.SentinelAddress)
			redis.ClusterAddress = nil
			redis.SentinelAddress = nil
			require.Equal(t, cfg.Client.RateLimit, got.Client.RateLimit)
			resolved := got.RateLimitRedis()
			require.Empty(t, resolved.ClusterAddress)
			require.Empty(t, resolved.SentinelAddress)
			resolved.ClusterAddress = nil
			resolved.SentinelAddress = nil
			require.Equal(t, cfg.Engine.Redis.RedisPrefixed, resolved)
		})
	}
}

func TestConfigRateLimitValidation(t *testing.T) {
	for _, tt := range []struct {
		name, limits, message string
	}{
		{"disabled layer", `"client_command":{"map_remove":{"buckets":[{"interval":"900ms","rate":1}]}}`, "client_command.map_remove.buckets[0].interval"},
		{"negative rate", `"user_command":{"untrack":{"buckets":[{"interval":"1s","rate":-1}]}}`, "user_command.untrack.buckets[0].rate"},
		{"zero rate", `"client_error":{"total":{"buckets":[{"interval":"1s","rate":0}]}}`, "client_error.total.buckets[0].rate"},
		{"long interval", `"redis_user_command":{"default":{"buckets":[{"interval":"2h","rate":1}]}}`, "redis_user_command.default.buckets[0].interval"},
		{"missing namespace", `"client_command":{"publish":{"namespace_overrides":[{"enabled":true}]}}`, "client_command.publish.namespace_overrides[0].namespace_name"},
		{"duplicate namespace", `"client_command":{"publish":{"namespace_overrides":[{"namespace_name":"chat"},{"namespace_name":"chat"}]}}`, "client_command.publish.namespace_overrides[1].namespace_name"},
		{"bad override bucket", `"user_command":{"unsubscribe":{"namespace_overrides":[{"namespace_name":"chat","buckets":[{"interval":"1s","rate":0}]}]}}`, "user_command.unsubscribe.namespace_overrides[0].buckets[0].rate"},
		{"missing method", `"user_command":{"rpc":{"method_overrides":[{"enabled":true}]}}`, "user_command.rpc.method_overrides[0].method"},
		{"both overrides", `"client_command":{"rpc":{"method_override":{},"method_overrides":[]}}`, "client_command.rpc cannot use both method_overrides and method_override"},
		{"legacy invalid bucket", `"user_command":{"rpc":{"method_override":{"chat.Get":{"buckets":[{"interval":"1s","rate":0}]}}}}`, `user_command.rpc.method_override["chat.Get"].buckets[0].rate`},
		{"redis unsubscribe", `"redis_user_command":{"unsubscribe":{"enabled":false}}`, "redis_user_command.unsubscribe is unsupported"},
		{"redis untrack", `"redis_user_command":{"untrack":{}}`, "redis_user_command.untrack is unsupported"},
		{"redis total", `"redis_user_command":{"total":{"enabled":true}}`, "redis_user_command.total is unsupported"},
		{"reuse memory engine", `"redis_user_command":{"enabled":true,"redis":{"reuse_from_engine":true}}`, "redis_user_command.redis.reuse_from_engine requires engine.type redis"},
		{"conflicting redis topologies", `"redis_user_command":{"enabled":true,"redis":{"sentinel_address":["a:26379"],"cluster_address":["b:6379"]}}`, "redis_user_command.redis cannot use both Cluster and Sentinel"},
		{"missing sentinel master", `"redis_user_command":{"enabled":true,"redis":{"sentinel_address":["a:26379"]}}`, "redis_user_command.redis.sentinel_master_name is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rate.json")
			require.NoError(t, os.WriteFile(path, []byte(fmt.Sprintf(`{"client":{"rate_limit":{%s}}}`, tt.limits)), 0o600))
			cfg, _, err := GetConfig(nil, path)
			if err == nil {
				err = cfg.Validate()
			}
			require.ErrorContains(t, err, rateLimitPath+tt.message)
		})
	}
}

func TestConfigRateLimitLegacyUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"client":{"rate_limit":{"client_command":{"rpc":{"method_override":{"chat.Get":{"enabled":true,"typo":"value"}}}}}}}`), 0o600))
	_, meta := getConfig(t, path)
	require.Equal(t, []string{"client.rate_limit.client_command.rpc.method_override[chat.Get].typo"}, meta.UnknownKeys)
}

func TestConfigRateLimitEnv(t *testing.T) {
	t.Setenv(brand.EnvVar("CLIENT_RATE_LIMIT_CLIENT_COMMAND_ENABLED"), "true")
	t.Setenv(brand.EnvVar("CLIENT_RATE_LIMIT_CLIENT_COMMAND_PUBLISH_BUCKETS"), `[{"interval":"1s","rate":10}]`)
	t.Setenv(brand.EnvVar("CLIENT_RATE_LIMIT_CLIENT_COMMAND_PUBLISH_NAMESPACE_OVERRIDES"), `[{"namespace_name":"chat","enabled":true}]`)
	t.Setenv(brand.EnvVar("CLIENT_RATE_LIMIT_USER_COMMAND_RPC_METHOD_OVERRIDES"), `[{"method":"chat.Get","enabled":true}]`)
	t.Setenv(brand.EnvVar("PROMETHEUS_CHANNEL_NAMESPACE_RESOLUTION"), "true")
	cfg, meta := getConfig(t, "")
	require.Empty(t, meta.UnknownEnvs)
	require.NoError(t, cfg.Validate())
	require.True(t, cfg.Client.RateLimit.ClientCommand.Enabled)
	require.Equal(t, 10, cfg.Client.RateLimit.ClientCommand.Publish.Buckets[0].Rate)
	require.Equal(t, "chat", cfg.Client.RateLimit.ClientCommand.Publish.NamespaceOverrides[0].NamespaceName)
	require.Equal(t, "chat.Get", cfg.Client.RateLimit.UserCommand.RPC.MethodOverrides[0].Method)
	require.True(t, cfg.Prometheus.ChannelNamespaceResolution)

	t.Setenv(brand.EnvVar("CLIENT_RATE_LIMIT_REDIS_USER_COMMAND_UNTRACK_ENABLED"), "false")
	_, _, err := GetConfig(nil, "")
	require.ErrorContains(t, err, "redis_user_command.untrack is unsupported")
}

func FuzzRateLimitFileDecode(f *testing.F) {
	f.Add(`{"client":{"rate_limit":{"client_command":{"rpc":{"method_override":{"chat.Get":{"enabled":true,"buckets":[{"interval":"1s","rate":10}]}}}}}}}`)
	f.Add(`{"client":{"rate_limit":{"redis_user_command":{"unsubscribe":{}}}}}`)
	f.Add(`{"client":{"rate_limit":{"user_command":{"rpc":{"method_override":{},"method_overrides":[]}}}}}`)
	f.Fuzz(func(t *testing.T, data string) {
		registry := rateLimitDecoder{registry: viper.NewCodecRegistry()}
		decoder, err := registry.Decoder("json")
		require.NoError(t, err)
		if err := decoder.Decode([]byte(data), make(map[string]any)); err != nil {
			return
		}
		var cfg Config
		registry.apply(&cfg)
		_ = cfg.validateRateLimits()
	})
}
