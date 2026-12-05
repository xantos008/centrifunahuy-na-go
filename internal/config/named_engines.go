// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/config/envconfig"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func (c *Config) processNamedEngineEnv(known map[string]envconfig.VarInfo) error {
	process := func(group, name string, item interface{}) error {
		prefix := brand.EnvVar(group+"_") + configtypes.NameForEnv(name)
		info, err := envconfig.Process(prefix, item)
		if err != nil {
			return fmt.Errorf("error processing env %s: %w", group, redactEngineEnvError(err, prefix+"_"))
		}
		extendKnownEnvVars(known, info)
		return nil
	}
	for i := range c.Brokers {
		item := &c.Brokers[i]
		if err := process("BROKERS", item.Name, item); err != nil {
			return err
		}
	}
	for i := range c.PresenceManagers {
		item := &c.PresenceManagers[i]
		if err := process("PRESENCE_MANAGERS", item.Name, item); err != nil {
			return err
		}
	}
	for i := range c.MapBrokers {
		item := &c.MapBrokers[i]
		if err := process("MAP_BROKERS", item.Name, item); err != nil {
			return err
		}
	}
	return nil
}

// Engine connection settings can contain credentials. An invalid value may
// also be a credential assigned to the wrong setting.
func redactEngineEnvError(err error, prefix string) error {
	var parseErr *envconfig.ParseError
	if errors.As(err, &parseErr) && strings.HasPrefix(parseErr.KeyName, strings.ToUpper(prefix)) {
		return fmt.Errorf("invalid value for %s (expected %s)", parseErr.KeyName, parseErr.TypeName)
	}
	return err
}

var mapBrokerTypes = []string{"memory", "redis", "postgres"}

func validateNamedEngineName(group, name string, seen map[string]string) error {
	if !configtypes.ValidNamedEngineName(name) {
		return fmt.Errorf("%s name must be nonempty and contain only ASCII letters, numbers, underscores, dots or hyphens", group)
	}
	key := strings.ToUpper(configtypes.NameForEnv(name))
	if previous, ok := seen[key]; ok {
		if previous == name {
			return fmt.Errorf("duplicate %s name %q", group, name)
		}
		return fmt.Errorf("%s names %q and %q use the same environment prefix", group, previous, name)
	}
	seen[key] = name
	return nil
}

func (c *Config) validateNamedEngines() error {
	seen := make(map[string]string)
	for _, item := range c.Brokers {
		if err := validateNamedEngineName("brokers", item.Name, seen); err != nil {
			return err
		}
		if !item.Enabled {
			continue
		}
		switch item.Type {
		case "redis":
			if err := validateRedisPubSub(fmt.Sprintf("brokers %q redis", item.Name), item.Redis.RedisPrefixed, item.Redis.RedisPubSub, false); err != nil {
				return err
			}
		case "nats":
		case "postgres":
			if strings.TrimSpace(item.Postgres.DSN) == "" {
				return fmt.Errorf("brokers %q: postgres.dsn is required", item.Name)
			}
		default:
			return fmt.Errorf("brokers %q: unsupported type %q, use redis, nats or postgres", item.Name, item.Type)
		}
	}
	clear(seen)
	for _, item := range c.PresenceManagers {
		if err := validateNamedEngineName("presence_managers", item.Name, seen); err != nil {
			return err
		}
		if !item.Enabled {
			continue
		}
		if item.Type != "redis" {
			return fmt.Errorf("presence_managers %q: unsupported type %q, use redis", item.Name, item.Type)
		}
		if err := validateRedisPresenceReads(fmt.Sprintf("presence_managers %q redis", item.Name), item.Redis.Redis, item.Redis.RedisPresenceManagerCommon); err != nil {
			return err
		}
	}
	clear(seen)
	for _, item := range c.MapBrokers {
		if err := validateNamedEngineName("map_brokers", item.Name, seen); err != nil {
			return err
		}
		if !item.Enabled {
			continue
		}
		if !slices.Contains(mapBrokerTypes, item.Type) {
			return fmt.Errorf("map_brokers %q: unsupported type %q, use memory, redis or postgres", item.Name, item.Type)
		}
		if err := validateMapBrokerCache(fmt.Sprintf("map_brokers %q cache", item.Name), item.Cache); err != nil {
			return err
		}
		if item.Type == "postgres" && strings.TrimSpace(item.Postgres.DSN) == "" {
			return fmt.Errorf("map_brokers %q: postgres.dsn is required", item.Name)
		}
		if item.Type == "redis" {
			if err := validateRedisPubSub(fmt.Sprintf("map_brokers %q redis", item.Name), item.Redis.RedisPrefixed, item.Redis.RedisPubSub, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Config) validateController() error {
	if !c.Controller.Enabled {
		return nil
	}
	switch c.Controller.Type {
	case "redis", "nats":
	case "postgres":
		if strings.TrimSpace(c.Controller.Postgres.DSN) == "" {
			return fmt.Errorf("controller.postgres.dsn is required")
		}
		if dsn := c.Controller.Postgres.ReplicaDSN; dsn != "" {
			if _, err := configtypes.ParsePostgresControllerReplicaDSN(dsn); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unknown controller type: %s", c.Controller.Type)
	}
	return nil
}

func (c *Config) validateEngineRoutes(opts *configtypes.ChannelOptions) error {
	if opts.BrokerName != "" {
		i := slices.IndexFunc(c.Brokers, func(item configtypes.NamedBroker) bool {
			return item.Name == opts.BrokerName && item.Enabled
		})
		if i < 0 {
			return fmt.Errorf("broker_name %q does not refer to an enabled broker", opts.BrokerName)
		}
		broker := &c.Brokers[i]
		if broker.Type == "nats" {
			if opts.HistorySize != 0 || opts.HistoryTTL != 0 || opts.ForceRecovery || opts.AllowRecovery ||
				opts.ForcePositioning || opts.AllowPositioning || opts.CacheEmptyProxyEnabled {
				return fmt.Errorf("NATS broker %q does not support history, recovery or positioning", opts.BrokerName)
			}
			if broker.Nats.RawMode.Enabled && (opts.JoinLeave || opts.ForcePushJoinLeave) {
				return fmt.Errorf("NATS broker %q in raw mode does not support join/leave", opts.BrokerName)
			}
		}
	}
	if opts.PresenceManagerName != "" {
		if !slices.ContainsFunc(c.PresenceManagers, func(item configtypes.NamedPresenceManager) bool {
			return item.Name == opts.PresenceManagerName && item.Enabled
		}) {
			return fmt.Errorf("presence_manager_name %q does not refer to an enabled presence manager", opts.PresenceManagerName)
		}
	}
	if opts.Map.BrokerName != "" && !slices.ContainsFunc(c.MapBrokers, func(item configtypes.NamedMapBroker) bool {
		return item.Name == opts.Map.BrokerName && item.Enabled
	}) {
		return fmt.Errorf("map.broker_name %q does not refer to an enabled map broker", opts.Map.BrokerName)
	}
	return nil
}
