// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func (c Config) UserStatusRedis() configtypes.RedisPrefixed {
	if c.UserStatus.Redis.ReuseFromEngine {
		return c.Engine.Redis.RedisPrefixed
	}
	return c.UserStatus.Redis.RedisPrefixed
}

func (c *Config) prepareUserStatus() error {
	c.userStatusStateRegex = nil
	if !c.UserStatus.Enabled {
		return nil
	}
	if c.UserStatus.StorageType != "redis" {
		return errors.New("user_status.storage_type must be redis")
	}
	if c.UserStatus.ExpireInterval.ToDuration() < time.Millisecond {
		return errors.New("user_status.expire_interval must be at least one millisecond")
	}
	if c.UserStatus.Redis.ReuseFromEngine && c.Engine.Type != "redis" {
		return errors.New("user_status.redis.reuse_from_engine requires engine.type redis")
	}
	if c.UserStatus.StateRegex != "" {
		pattern, err := regexp.Compile(c.UserStatus.StateRegex)
		if err != nil {
			return fmt.Errorf("user_status.state_regex: %w", err)
		}
		c.userStatusStateRegex = pattern
	}
	return nil
}

// AllowsUserStatusState reports whether a custom state satisfies the configured
// pattern. Empty state preserves the stored state and bypasses the pattern.
func (c *Config) AllowsUserStatusState(state string) bool {
	return state == "" || c.userStatusStateRegex == nil || c.userStatusStateRegex.MatchString(state)
}
