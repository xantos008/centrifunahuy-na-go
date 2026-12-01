// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
)

func TestRevocationConfigActivation(t *testing.T) {
	cfg := DefaultConfig()
	require.False(t, cfg.UserBlock.Active())
	require.False(t, cfg.TokenRevoke.Active())
	require.False(t, cfg.UserTokensInvalidate.Active())
	require.NoError(t, cfg.Validate())

	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"user_block": {"enabled": true},
		"token_revoke": {"storage_type": "redis", "redis": {"address": "127.0.0.1:7381"}},
		"user_tokens_invalidate": {"storage_type": "database"},
		"database": {"enabled": true, "postgresql": {"dsn": "postgres://127.0.0.1:5432/revocation"}}
	}`), 0o600))
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.True(t, cfg.UserBlock.Active())
	require.True(t, cfg.TokenRevoke.Active())
	require.True(t, cfg.UserTokensInvalidate.Active())
	require.Equal(t, "memory", cfg.UserBlock.StorageType)
	require.Equal(t, []string{"127.0.0.1:7381"}, cfg.TokenRevoke.Redis.Address)
	require.Equal(t, "postgres://127.0.0.1:5432/revocation", cfg.Database.PostgreSQL.DSN)
	require.NoError(t, cfg.Validate())
}

func TestRevocationConfigInvalidStorage(t *testing.T) {
	cfg := DefaultConfig()
	cfg.UserBlock.StorageType = "local"
	require.ErrorContains(t, cfg.Validate(), "user_block.storage_type")

	cfg = DefaultConfig()
	cfg.TokenRevoke.StorageType = "database"
	require.ErrorContains(t, cfg.Validate(), "token_revoke.storage_type database requires database.enabled")
	cfg.Database.Enabled = true
	cfg.Database.PostgreSQL.DSN = " "
	require.ErrorContains(t, cfg.Validate(), "database.postgresql.dsn")
}

func TestRevocationConfigRedisSingleShard(t *testing.T) {
	cfg := DefaultConfig()
	cfg.UserTokensInvalidate.StorageType = "redis"
	redis := &cfg.UserTokensInvalidate.Redis
	redis.Address = []string{"127.0.0.1:6379", "127.0.0.1:6380"}
	require.ErrorContains(t, cfg.Validate(), "user_tokens_invalidate.redis only supports one Redis shard")
	redis.Address = nil
	require.ErrorContains(t, cfg.Validate(), "requires a Redis address")

	redis.ClusterAddress = []string{"127.0.0.1:6379", "127.0.0.1:6380"}
	require.ErrorContains(t, cfg.Validate(), "only supports one Redis shard")
	redis.ClusterAddress = []string{"127.0.0.1:6379,127.0.0.1:6380"}
	require.NoError(t, cfg.Validate())

	redis.ClusterAddress = nil
	redis.SentinelAddress = []string{"127.0.0.1:26379", "127.0.0.1:26380"}
	require.ErrorContains(t, cfg.Validate(), "only supports one Redis shard")
	redis.SentinelAddress = []string{"127.0.0.1:26379,127.0.0.1:26380"}
	require.ErrorContains(t, cfg.Validate(), "sentinel_master_name is required")
	redis.SentinelMasterName = "mymaster"
	require.NoError(t, cfg.Validate())
}

func TestRevocationConfigRejectsRedisReuse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"user_block": {"storage_type": "redis", "redis": {"reuse_from_engine": true}}
	}`), 0o600))
	_, _, err := GetConfig(nil, path)
	require.ErrorContains(t, err, "user_block.redis.reuse_from_engine is unsupported")

	t.Setenv(brand.EnvVar("TOKEN_REVOKE_REDIS_REUSE_FROM_ENGINE"), "true")
	_, _, err = GetConfig(nil, "")
	require.ErrorContains(t, err, "token_revoke.redis.reuse_from_engine is unsupported")
}
