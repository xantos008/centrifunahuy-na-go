// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func (c Config) validateRevocation() error {
	if c.Database.Enabled && strings.TrimSpace(c.Database.PostgreSQL.DSN) == "" {
		return errors.New("database.postgresql.dsn is required when database.enabled is true")
	}
	for _, feature := range []struct {
		key string
		cfg configtypes.Revocation
	}{
		{"user_block", c.UserBlock},
		{"token_revoke", c.TokenRevoke},
		{"user_tokens_invalidate", c.UserTokensInvalidate},
	} {
		switch feature.cfg.StorageType {
		case "", "memory":
		case "redis":
			redis := feature.cfg.Redis
			switch {
			case len(redis.ClusterAddress) > 0 && len(redis.SentinelAddress) > 0:
				return fmt.Errorf("%s.redis cannot use both Cluster and Sentinel", feature.key)
			case len(redis.Address) > 1 || len(redis.ClusterAddress) > 1 || len(redis.SentinelAddress) > 1:
				return fmt.Errorf("%s.redis only supports one Redis shard", feature.key)
			case len(redis.ClusterAddress) == 0 && len(redis.SentinelAddress) == 0 && len(redis.Address) == 0:
				return fmt.Errorf("%s.redis requires a Redis address", feature.key)
			case len(redis.SentinelAddress) > 0 && strings.TrimSpace(redis.SentinelMasterName) == "":
				return fmt.Errorf("%s.redis.sentinel_master_name is required when using Sentinel", feature.key)
			}
		case "database":
			if !c.Database.Enabled {
				return fmt.Errorf("%s.storage_type database requires database.enabled", feature.key)
			}
		default:
			return fmt.Errorf("%s.storage_type must be memory, redis, or database", feature.key)
		}
	}
	return nil
}

// rejectRevocationRedisReuse rejects this unsupported key in the file or
// environment without exposing it through the configuration schema.
func rejectRevocationRedisReuse(unknownKeys []string) error {
	for _, feature := range []string{"user_block", "token_revoke", "user_tokens_invalidate"} {
		key := feature + ".redis.reuse_from_engine"
		env := brand.EnvVar(strings.ToUpper(feature) + "_REDIS_REUSE_FROM_ENGINE")
		_, envSet := os.LookupEnv(env)
		if envSet || slices.Contains(unknownKeys, key) {
			return fmt.Errorf("%s is unsupported", key)
		}
	}
	return nil
}
