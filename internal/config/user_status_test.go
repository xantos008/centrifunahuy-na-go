// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUserStatusConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"engine": {"type": "redis", "redis": {"address": "127.0.0.1:7380", "prefix": "engine"}},
		"user_status": {"enabled": true, "state_regex": "^working$", "redis": {"address": "127.0.0.1:7381", "prefix": "status"}}
	}`), 0o600))
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.True(t, cfg.UserStatus.Enabled)
	require.Equal(t, 30*24*time.Hour, cfg.UserStatus.ExpireInterval.ToDuration())
	require.Equal(t, "redis", cfg.UserStatus.StorageType)
	require.Equal(t, "status", cfg.UserStatusRedis().Prefix)
	require.Equal(t, []string{"127.0.0.1:7381"}, cfg.UserStatusRedis().Address)
	require.NoError(t, cfg.Validate())
	container, err := NewContainer(cfg)
	require.NoError(t, err)
	require.True(t, container.ConfigRef().AllowsUserStatusState(""))
	require.True(t, container.ConfigRef().AllowsUserStatusState("working"))
	require.False(t, container.ConfigRef().AllowsUserStatusState("away"))
	cfg.UserStatus.StateRegex = "["
	require.ErrorContains(t, cfg.Validate(), "user_status.state_regex")
	cfg.UserStatus.StateRegex = ""

	cfg.UserStatus.Redis.ReuseFromEngine = true
	require.Equal(t, "engine", cfg.UserStatusRedis().Prefix)
	require.Equal(t, []string{"127.0.0.1:7380"}, cfg.UserStatusRedis().Address)
	require.NoError(t, cfg.Validate())
	cfg.Engine.Type = "memory"
	require.ErrorContains(t, cfg.Validate(), "user_status.redis.reuse_from_engine")
	cfg.UserStatus.Redis.ReuseFromEngine = false
	cfg.UserStatus.ExpireInterval = 0
	require.ErrorContains(t, cfg.Validate(), "user_status.expire_interval")
	cfg.UserStatus.StorageType = "memory"
	require.ErrorContains(t, cfg.Validate(), "user_status.storage_type")
}
