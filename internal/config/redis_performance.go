// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const maxShardedPubSubPartitions = 4096

// RedisPerformanceChanged reports whether the effective default component
// configurations differ for a component using Redis offload or sharded PUB/SUB.
// Named components have a separate restart guard.
func (c *Config) RedisPerformanceChanged(next *Config) bool {
	return !reflect.DeepEqual(c.redisPerformanceComponents(), next.redisPerformanceComponents())
}

type redisPerformanceComponents struct {
	engineBroker   configtypes.RedisBroker
	enginePresence configtypes.RedisPresenceManager
	brokerType     string
	broker         configtypes.RedisBroker
	presence       configtypes.RedisPresenceManager
	mapBroker      configtypes.RedisMapBroker
}

func (c *Config) redisPerformanceComponents() redisPerformanceComponents {
	var components redisPerformanceComponents
	if c.Engine.Type == "redis" {
		cfg := c.Engine.Redis
		replica := hasRedisReplica(cfg.Redis)
		if !c.Broker.Enabled && (replica || cfg.RedisPubSub != (configtypes.RedisPubSub{})) {
			components.engineBroker = configtypes.RedisBroker{RedisPrefixed: cfg.RedisPrefixed, RedisBrokerCommon: cfg.RedisBrokerCommon}
		}
		if !c.PresenceManager.Enabled && (replica || cfg.PresenceReadFromReplica) {
			components.enginePresence = configtypes.RedisPresenceManager{RedisPrefixed: cfg.RedisPrefixed, RedisPresenceManagerCommon: cfg.RedisPresenceManagerCommon}
		}
	}
	if cfg := c.Broker.Redis; c.Broker.Enabled && (c.Broker.Type == "redis" || c.Broker.Type == "redisnats") &&
		(hasRedisReplica(cfg.Redis) || cfg.RedisPubSub != (configtypes.RedisPubSub{})) {
		components.brokerType, components.broker = c.Broker.Type, cfg
	}
	if cfg := c.PresenceManager.Redis; c.PresenceManager.Enabled && c.PresenceManager.Type == "redis" &&
		(hasRedisReplica(cfg.Redis) || cfg.PresenceReadFromReplica) {
		components.presence = cfg
	}
	if cfg := c.MapBroker.Redis; c.MapBroker.Type == "redis" &&
		(hasRedisReplica(cfg.Redis) || cfg.RedisPubSub != (configtypes.RedisPubSub{})) {
		components.mapBroker = cfg
	}
	return components
}

func hasRedisReplica(cfg configtypes.Redis) bool {
	return cfg.ReplicaClient.Enabled || slices.ContainsFunc(redisPerformanceShards(cfg), func(shard redisPerformanceShard) bool {
		return shard.replica
	})
}

func (c *Config) validateRedisPerformance() error {
	if c.Engine.Type == "redis" && (!c.Broker.Enabled || !c.PresenceManager.Enabled) {
		cfg := c.Engine.Redis
		if !c.Broker.Enabled {
			if err := validateRedisPubSub("engine.redis", cfg.RedisPrefixed, cfg.RedisPubSub, false); err != nil {
				return err
			}
		}
		if !c.PresenceManager.Enabled {
			if err := validateRedisPresenceReads("engine.redis", cfg.Redis, cfg.RedisPresenceManagerCommon); err != nil {
				return err
			}
		}
	}
	if c.Broker.Enabled && (c.Broker.Type == "redis" || c.Broker.Type == "redisnats") {
		cfg := c.Broker.Redis
		if err := validateRedisPubSub("broker.redis", cfg.RedisPrefixed, cfg.RedisPubSub, false); err != nil {
			return err
		}
	}
	if c.PresenceManager.Enabled && c.PresenceManager.Type == "redis" {
		cfg := c.PresenceManager.Redis
		if err := validateRedisPresenceReads("presence_manager.redis", cfg.Redis, cfg.RedisPresenceManagerCommon); err != nil {
			return err
		}
	}
	if c.MapBroker.Type == "redis" {
		cfg := c.MapBroker.Redis
		if err := validateRedisPubSub("map_broker.redis", cfg.RedisPrefixed, cfg.RedisPubSub, true); err != nil {
			return err
		}
	}
	return nil
}

func validateRedisPubSub(path string, cfg configtypes.RedisPrefixed, pubSub configtypes.RedisPubSub, mapBroker bool) error {
	partitions := pubSub.ShardedPubSubPartitions
	if partitions < 0 || partitions > maxShardedPubSubPartitions {
		return fmt.Errorf("%s.sharded_pub_sub_partitions must be between 0 and %d", path, maxShardedPubSubPartitions)
	}
	if pubSub.UsePrecomputedPartitionTags && (partitions < 16 || partitions&(partitions-1) != 0) {
		return fmt.Errorf("%s.use_precomputed_partition_tags requires sharded_pub_sub_partitions to be a power of two from 16 to %d", path, maxShardedPubSubPartitions)
	}
	if pubSub.GroupShardedPubSubByNode && partitions == 0 {
		return fmt.Errorf("%s.group_sharded_pub_sub_by_node requires positive sharded_pub_sub_partitions", path)
	}
	if partitions > 0 && strings.Contains(cfg.Prefix, "{") {
		return fmt.Errorf("%s.prefix must not contain an opening brace when using sharded PUB/SUB", path)
	}
	for _, shard := range redisPerformanceShards(cfg.Redis) {
		if partitions > 0 && (shard.mode == "sentinel" || shard.mode == "standalone") {
			return fmt.Errorf("%s.sharded_pub_sub_partitions requires Redis Cluster", path)
		}
		if mapBroker && partitions == 0 && shard.mode == "cluster" {
			return fmt.Errorf("%s.sharded_pub_sub_partitions must be positive for a Redis Cluster map broker", path)
		}
		if pubSub.SubscribeOnReplica {
			if err := validateRedisReplica(path, "subscribe_on_replica", shard); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateRedisPresenceReads(path string, cfg configtypes.Redis, presence configtypes.RedisPresenceManagerCommon) error {
	if !presence.PresenceReadFromReplica {
		return nil
	}
	if !presence.PresenceHashFieldTTL {
		return fmt.Errorf("%s.presence_read_from_replica requires presence_hash_field_ttl (Redis 7.4+)", path)
	}
	for _, shard := range redisPerformanceShards(cfg) {
		if err := validateRedisReplica(path, "presence_read_from_replica", shard); err != nil {
			return err
		}
	}
	return nil
}

type redisPerformanceShard struct {
	mode    string
	replica bool
}

// redisPerformanceShards inspects explicit topology and replica settings. A
// plain TCP address leaves topology detection to rueidis at startup.
func redisPerformanceShards(cfg configtypes.Redis) []redisPerformanceShard {
	defaults := redisPerformanceShard{replica: cfg.ReplicaClient.Enabled}
	switch {
	case len(cfg.ClusterAddress) > 0:
		defaults.mode = "cluster"
		return []redisPerformanceShard{defaults}
	case len(cfg.SentinelAddress) > 0:
		defaults.mode = "sentinel"
		return []redisPerformanceShard{defaults}
	case len(cfg.Address) == 0:
		return []redisPerformanceShard{defaults}
	}
	shards := make([]redisPerformanceShard, 0, len(cfg.Address))
	for _, address := range cfg.Address {
		shard := defaults
		if u, err := url.Parse(address); err == nil {
			query := u.Query()
			switch {
			case u.Scheme == "redis+cluster":
				shard.mode = "cluster"
			case u.Scheme == "redis+sentinel" || u.Scheme == "rediss+sentinel" || query.Get("sentinel_master_name") != "":
				shard.mode = "sentinel"
			case u.Scheme == "unix":
				shard.mode = "standalone"
			}
			if query.Has("replica_client_enabled") {
				shard.replica, _ = strconv.ParseBool(query.Get("replica_client_enabled"))
			}
		}
		shards = append(shards, shard)
	}
	return shards
}

func validateRedisReplica(path, field string, shard redisPerformanceShard) error {
	if !shard.replica {
		return fmt.Errorf("%s.%s requires replica_client.enabled for every shard", path, field)
	}
	if shard.mode == "standalone" {
		return fmt.Errorf("%s.%s requires Redis Cluster or Sentinel", path, field)
	}
	return nil
}
