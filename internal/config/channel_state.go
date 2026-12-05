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

// HasChannelStateFor reports whether the selected presence manager handles
// channel state events. An empty name selects the default manager.
func (c *Config) HasChannelStateFor(name string) bool {
	opts := &c.Channel.WithoutNamespace
	return opts.StateProxyEnabled && opts.PresenceManagerName == name || slices.ContainsFunc(c.Channel.Namespaces, func(ns configtypes.ChannelNamespace) bool {
		return ns.StateProxyEnabled && ns.PresenceManagerName == name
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

// ChannelStatePresenceFor returns the effective Redis presence configuration
// for the given manager. An empty name selects the default manager.
func (c *Config) ChannelStatePresenceFor(name string) (configtypes.RedisPresenceManager, bool) {
	if name == "" {
		return c.ChannelStatePresence()
	}
	for _, manager := range c.PresenceManagers {
		if manager.Name == name && manager.Enabled && manager.Type == "redis" {
			return manager.Redis, true
		}
	}
	return configtypes.RedisPresenceManager{}, false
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
	seen := make(map[string]bool)
	check := func(opts *configtypes.ChannelOptions) error {
		if !opts.StateProxyEnabled || seen[opts.PresenceManagerName] {
			return nil
		}
		seen[opts.PresenceManagerName] = true
		return c.validateChannelStatePresence(opts.PresenceManagerName)
	}
	if err := check(&c.Channel.WithoutNamespace); err != nil {
		return err
	}
	for i := range c.Channel.Namespaces {
		if err := check(&c.Channel.Namespaces[i].ChannelOptions); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateChannelStatePresence(name string) error {
	presence, ok := c.ChannelStatePresenceFor(name)
	if !ok {
		return errors.New("state_proxy_enabled requires a Redis presence manager")
	}
	path := "engine.redis.channel_state"
	if name != "" {
		path = fmt.Sprintf("presence_managers %q redis.channel_state", name)
	} else if c.PresenceManager.Enabled {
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
