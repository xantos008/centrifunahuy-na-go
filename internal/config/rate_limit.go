// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const rateLimitPath = "client.rate_limit."

// RateLimitRedis returns the Redis settings used by the distributed command limiter.
func (c *Config) RateLimitRedis() configtypes.RedisPrefixed {
	rateLimit := &c.Client.RateLimit.RedisUserCommand
	if rateLimit.Redis.ReuseFromEngine {
		return c.Engine.Redis.RedisPrefixed
	}
	return rateLimit.Redis.RedisPrefixed
}

func (c *Config) validateRateLimits() error {
	limits := &c.Client.RateLimit
	for _, layer := range []struct {
		name    string
		base    *configtypes.RateLimitCommonCommands
		command func(string) (configtypes.RateLimitPolicy, []configtypes.RateLimitNamespaceOverride)
		extra   []string
	}{
		{"client_command", &limits.ClientCommand.RateLimitCommonCommands, limits.ClientCommand.Command, []string{"unsubscribe", "untrack"}},
		{"user_command", &limits.UserCommand.RateLimitCommonCommands, limits.UserCommand.Command, []string{"connect", "unsubscribe", "untrack"}},
		{"redis_user_command", &limits.RedisUserCommand.RateLimitCommonCommands, limits.RedisUserCommand.Command, []string{"connect"}},
	} {
		path := rateLimitPath + layer.name
		if err := validateRateLimitBuckets(path+".default", layer.base.Default.Buckets); err != nil {
			return err
		}
		for _, name := range []string{"subscribe", "publish", "history", "presence", "presence_stats", "refresh", "sub_refresh", "rpc", "map_publish", "map_remove", "track"} {
			if err := validateRateLimitCommand(path, layer.command, name); err != nil {
				return err
			}
		}
		for _, name := range layer.extra {
			if err := validateRateLimitCommand(path, layer.command, name); err != nil {
				return err
			}
		}
		if err := validateRateLimitRPC(path+".rpc", &layer.base.RPC); err != nil {
			return err
		}
	}

	for _, total := range []struct {
		layer   string
		buckets []configtypes.RateLimitBucket
	}{
		{"client_command", limits.ClientCommand.Total.Buckets},
		{"user_command", limits.UserCommand.Total.Buckets},
		{"client_error", limits.ClientError.Total.Buckets},
	} {
		if err := validateRateLimitBuckets(rateLimitPath+total.layer+".total", total.buckets); err != nil {
			return err
		}
	}

	if limits.RedisUserCommand.Enabled {
		path := rateLimitPath + "redis_user_command.redis"
		if limits.RedisUserCommand.Redis.ReuseFromEngine && c.Engine.Type != "redis" {
			return fmt.Errorf("%s.reuse_from_engine requires engine.type redis", path)
		}
		redis := c.RateLimitRedis()
		if len(redis.ClusterAddress) > 0 && len(redis.SentinelAddress) > 0 {
			return fmt.Errorf("%s cannot use both Cluster and Sentinel", path)
		}
		if len(redis.SentinelAddress) > 0 && strings.TrimSpace(redis.SentinelMasterName) == "" {
			return fmt.Errorf("%s.sentinel_master_name is required when using Sentinel", path)
		}
	}
	return nil
}

func validateRateLimitCommand(path string, command func(string) (configtypes.RateLimitPolicy, []configtypes.RateLimitNamespaceOverride), name string) error {
	path += "." + name
	policy, overrides := command(name)
	if err := validateRateLimitBuckets(path, policy.Buckets); err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(overrides))
	for i, override := range overrides {
		overridePath := fmt.Sprintf("%s.namespace_overrides[%d]", path, i)
		if strings.TrimSpace(override.NamespaceName) == "" {
			return fmt.Errorf("%s.namespace_name is required", overridePath)
		}
		if _, ok := seen[override.NamespaceName]; ok {
			return fmt.Errorf("%s.namespace_name duplicates an earlier override", overridePath)
		}
		seen[override.NamespaceName] = struct{}{}
		if err := validateRateLimitBuckets(overridePath, override.Buckets); err != nil {
			return err
		}
	}
	return nil
}

func validateRateLimitRPC(path string, rpc *configtypes.RateLimitRPC) error {
	if rpc.MethodOverrides != nil && rpc.MethodOverride != nil {
		return fmt.Errorf("%s cannot use both method_overrides and method_override", path)
	}
	seen := make(map[string]struct{}, len(rpc.MethodOverrides))
	for i, override := range rpc.MethodOverrides {
		overridePath := fmt.Sprintf("%s.method_overrides[%d]", path, i)
		if strings.TrimSpace(override.Method) == "" {
			return fmt.Errorf("%s.method is required", overridePath)
		}
		if _, ok := seen[override.Method]; ok {
			return fmt.Errorf("%s.method duplicates an earlier override", overridePath)
		}
		seen[override.Method] = struct{}{}
		if err := validateRateLimitBuckets(overridePath, override.Buckets); err != nil {
			return err
		}
	}
	for _, method := range slices.Sorted(maps.Keys(rpc.MethodOverride)) {
		overridePath := fmt.Sprintf("%s.method_override[%q]", path, method)
		if strings.TrimSpace(method) == "" {
			return fmt.Errorf("%s requires a method name", overridePath)
		}
		if err := validateRateLimitBuckets(overridePath, rpc.MethodOverride[method].Buckets); err != nil {
			return err
		}
	}
	return nil
}

func validateRateLimitBuckets(path string, buckets []configtypes.RateLimitBucket) error {
	for i, bucket := range buckets {
		interval := bucket.Interval.ToDuration()
		if interval < time.Second || interval > time.Hour {
			return fmt.Errorf("%s.buckets[%d].interval must be between 1s and 1h", path, i)
		}
		if bucket.Rate <= 0 {
			return fmt.Errorf("%s.buckets[%d].rate must be positive", path, i)
		}
	}
	return nil
}
