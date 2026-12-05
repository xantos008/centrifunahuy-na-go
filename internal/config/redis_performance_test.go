// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestRedisPerformanceConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "redis.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"engine":{"type":"redis","redis":{
			"replica_client":{"enabled":true},
			"subscribe_on_replica":true,"sharded_pub_sub_partitions":128,
			"use_precomputed_partition_tags":true,"group_sharded_pub_sub_by_node":true,
			"presence_hash_field_ttl":true,"presence_read_from_replica":true
		}},
		"broker":{"enabled":true,"type":"redis","redis":{
			"sharded_pub_sub_partitions":64,"group_sharded_pub_sub_by_node":true
		}},
		"presence_manager":{"enabled":true,"type":"redis","redis":{
			"replica_client":{"enabled":true},"presence_hash_field_ttl":true,"presence_read_from_replica":true
		}},
		"map_broker":{"type":"redis","redis":{
			"cluster_address":["localhost:7000"],"replica_client":{"enabled":true},
			"sharded_pub_sub_partitions":32,"subscribe_on_replica":true,"use_precomputed_partition_tags":true
		}},
		"brokers":[{"name":"messages","enabled":true,"type":"redis","redis":{
			"subscribe_on_replica":true,"sharded_pub_sub_partitions":16,"use_precomputed_partition_tags":true
		}}],
		"presence_managers":[{"name":"online","enabled":true,"type":"redis","redis":{
			"replica_client":{"enabled":true},"presence_hash_field_ttl":true,"presence_read_from_replica":true
		}}],
		"map_brokers":[{"name":"maps","enabled":true,"type":"redis","redis":{
			"cluster_address":["localhost:7000"],"sharded_pub_sub_partitions":16,"group_sharded_pub_sub_by_node":true
		}}]
	}`), 0o600))
	t.Setenv(brand.EnvVar("BROKERS_MESSAGES_REDIS_REPLICA_CLIENT_ENABLED"), "true")
	t.Setenv(brand.EnvVar("MAP_BROKERS_MAPS_REDIS_SHARDED_PUB_SUB_PARTITIONS"), "256")

	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.Empty(t, meta.UnknownEnvs)
	require.NoError(t, cfg.Validate())
	require.True(t, cfg.Engine.Redis.ReplicaClient.Enabled)
	require.Equal(t, configtypes.RedisPubSub{
		SubscribeOnReplica: true, ShardedPubSubPartitions: 128,
		UsePrecomputedPartitionTags: true, GroupShardedPubSubByNode: true,
	}, cfg.Engine.Redis.RedisPubSub)
	require.True(t, cfg.Engine.Redis.PresenceReadFromReplica)
	require.True(t, cfg.PresenceManager.Redis.PresenceReadFromReplica)
	require.True(t, cfg.PresenceManagers[0].Redis.PresenceReadFromReplica)
	require.True(t, cfg.Brokers[0].Redis.ReplicaClient.Enabled)
	require.True(t, cfg.Brokers[0].Redis.SubscribeOnReplica)
	require.Equal(t, 64, cfg.Broker.Redis.ShardedPubSubPartitions)
	require.Equal(t, 32, cfg.MapBroker.Redis.ShardedPubSubPartitions)
	require.True(t, cfg.MapBroker.Redis.SubscribeOnReplica)
	require.Equal(t, 256, cfg.MapBrokers[0].Redis.ShardedPubSubPartitions)
}

func TestRedisPerformanceValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
		want   string
	}{
		{"negative partitions", func(c *Config) { c.Engine.Redis.ShardedPubSubPartitions = -1 }, "between 0 and 4096"},
		{"too many partitions", func(c *Config) { c.Engine.Redis.ShardedPubSubPartitions = 4097 }, "between 0 and 4096"},
		{"precomputed without partitions", func(c *Config) { c.Engine.Redis.UsePrecomputedPartitionTags = true }, "power of two"},
		{"precomputed unsupported size", func(c *Config) {
			c.Engine.Redis.ShardedPubSubPartitions = 24
			c.Engine.Redis.UsePrecomputedPartitionTags = true
		}, "power of two"},
		{"precomputed maximum size", func(c *Config) {
			c.Engine.Redis.ShardedPubSubPartitions = 4096
			c.Engine.Redis.UsePrecomputedPartitionTags = true
		}, ""},
		{"group without partitions", func(c *Config) { c.Engine.Redis.GroupShardedPubSubByNode = true }, "requires positive sharded_pub_sub_partitions"},
		{"prefix shadows tag", func(c *Config) {
			c.Engine.Redis.Prefix = "app{tag}"
			c.Engine.Redis.ShardedPubSubPartitions = 64
		}, "must not contain an opening brace"},
		{"sentinel partitions", func(c *Config) {
			c.Engine.Redis.SentinelAddress = []string{"localhost:26379"}
			c.Engine.Redis.ShardedPubSubPartitions = 32
		}, "requires Redis Cluster"},
		{"subscribe without replica", func(c *Config) { c.Engine.Redis.SubscribeOnReplica = true }, "requires replica_client.enabled"},
		{"replica with auto topology", func(c *Config) {
			c.Engine.Redis.Address = []string{"127.0.0.1:7000"}
			c.Engine.Redis.ReplicaClient.Enabled = true
			c.Engine.Redis.SubscribeOnReplica = true
		}, ""},
		{"replica through URL", func(c *Config) {
			c.Engine.Redis.Address = []string{"redis+cluster://localhost:7000?replica_client_enabled=true"}
			c.Engine.Redis.SubscribeOnReplica = true
		}, ""},
		{"mixed shard replica flags", func(c *Config) {
			c.Engine.Redis.Address = []string{
				"redis+cluster://localhost:7000",
				"redis+cluster://localhost:7001?replica_client_enabled=false",
			}
			c.Engine.Redis.ReplicaClient.Enabled = true
			c.Engine.Redis.SubscribeOnReplica = true
		}, "for every shard"},
		{"presence without hash TTL", func(c *Config) {
			c.Engine.Redis.ReplicaClient.Enabled = true
			c.Engine.Redis.PresenceReadFromReplica = true
		}, "requires presence_hash_field_ttl (Redis 7.4+)"},
		{"presence without replica", func(c *Config) {
			c.Engine.Redis.PresenceHashFieldTTL = true
			c.Engine.Redis.PresenceReadFromReplica = true
		}, "requires replica_client.enabled"},
		{"unix presence with replica", func(c *Config) {
			c.Engine.Redis.Address = []string{"unix:///tmp/redis.sock"}
			c.Engine.Redis.ReplicaClient.Enabled = true
			c.Engine.Redis.PresenceHashFieldTTL = true
			c.Engine.Redis.PresenceReadFromReplica = true
		}, "requires Redis Cluster or Sentinel"},
		{"explicit cluster map without partitions", func(c *Config) {
			c.MapBroker.Type = "redis"
			c.MapBroker.Redis.ClusterAddress = []string{"localhost:7000"}
		}, "must be positive for a Redis Cluster map broker"},
		{"named cluster map without partitions", func(c *Config) {
			c.MapBrokers = configtypes.NamedMapBrokers{{Name: "maps", Enabled: true, MapBroker: configtypes.MapBroker{Type: "redis"}}}
			c.MapBrokers[0].Redis.Address = []string{"redis+cluster://localhost:7000"}
		}, "map_brokers \"maps\" redis.sharded_pub_sub_partitions must be positive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Engine.Type = "redis"
			tc.change(&cfg)
			if tc.want == "" {
				require.NoError(t, cfg.Validate())
			} else {
				require.ErrorContains(t, cfg.Validate(), tc.want)
			}
		})
	}
}

func TestRedisPerformanceChanged(t *testing.T) {
	old := DefaultConfig()
	old.Engine.Type = "redis"
	next := old
	next.Engine.Redis.Address = []string{"localhost:7000"}
	require.False(t, old.RedisPerformanceChanged(&next))
	next.Engine.Redis.Address = []string{"redis+cluster://localhost:7000?replica_client_enabled=true"}
	require.True(t, old.RedisPerformanceChanged(&next))
	old = next
	next.Broker.Enabled = true
	require.True(t, old.RedisPerformanceChanged(&next))

	old = DefaultConfig()
	old.MapBroker.Type = "redis"
	old.MapBroker.Redis.ShardedPubSubPartitions = 32
	next = old
	next.Client.AllowAnonymousConnectWithoutToken = true
	require.False(t, old.RedisPerformanceChanged(&next))
	next.MapBroker.Redis.UsePrecomputedPartitionTags = true
	require.True(t, old.RedisPerformanceChanged(&next))
}
