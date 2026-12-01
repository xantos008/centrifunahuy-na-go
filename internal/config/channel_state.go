// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"errors"
	"fmt"
	"slices"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const maxChannelStatePartitions = 1024

func (c *Config) HasChannelState() bool {
	return c.Channel.WithoutNamespace.StateProxyEnabled || slices.ContainsFunc(c.Channel.Namespaces, func(ns configtypes.ChannelNamespace) bool {
		return ns.StateProxyEnabled
	})
}

// ChannelStatePresence returns the effective Redis presence configuration.
func (c *Config) ChannelStatePresence() (configtypes.RedisPresenceManager, bool) {
	if c.PresenceManager.Enabled {
		return c.PresenceManager.Redis, c.PresenceManager.Type == "redis"
	}
	return configtypes.RedisPresenceManager{
		RedisPrefixed:              c.Engine.Redis.RedisPrefixed,
		RedisPresenceManagerCommon: c.Engine.Redis.RedisPresenceManagerCommon,
	}, c.Engine.Type == "redis"
}

func (c *Config) validateChannelState() error {
	if !c.HasChannelState() {
		return nil
	}
	if err := validateProxy(DefaultProxyName, c.Channel.Proxy.State); err != nil {
		return fmt.Errorf("in channel.proxy.state: %w", err)
	}
	if c.Channel.Proxy.State.Timeout <= 0 {
		return errors.New("channel.proxy.state.timeout must be positive")
	}
	presence, ok := c.ChannelStatePresence()
	if !ok {
		return errors.New("state_proxy_enabled requires a Redis presence manager")
	}
	path := "engine.redis.channel_state"
	if c.PresenceManager.Enabled {
		path = "presence_manager.redis.channel_state"
	}
	if presence.ChannelState.NumPartitions < 1 || presence.ChannelState.NumPartitions > maxChannelStatePartitions {
		return fmt.Errorf("%s.num_partitions must be between 1 and %d", path, maxChannelStatePartitions)
	}
	if presence.ChannelState.VacatedEventDelay < 0 {
		return fmt.Errorf("%s.vacated_event_delay must be non-negative", path)
	}
	return nil
}
