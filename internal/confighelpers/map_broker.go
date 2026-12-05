// Modified by the Cedrazeka authors, 2026. See NOTICE.

package confighelpers

import (
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/centrifugal/centrifuge"
)

// CentrifugeRedisMapBroker creates a centrifuge.RedisMapBroker from config types.
func CentrifugeRedisMapBroker(n *centrifuge.Node, name, prefix string, shards []*centrifuge.RedisShard, cfg configtypes.RedisMapBrokerCommon) (*centrifuge.RedisMapBroker, error) {
	return centrifuge.NewRedisMapBroker(n, centrifuge.RedisMapBrokerConfig{
		Name:                        name,
		Shards:                      shards,
		Prefix:                      prefix,
		CleanupInterval:             cfg.CleanupInterval.ToDuration(),
		CleanupBatchSize:            cfg.CleanupBatchSize,
		IdempotentResultTTL:         cfg.IdempotentResultTTL.ToDuration(),
		SkipPubSub:                  cfg.SkipPubSub,
		SubscribeOnReplica:          cfg.SubscribeOnReplica,
		NumShardedPubSubPartitions:  cfg.ShardedPubSubPartitions,
		UsePrecomputedPartitionTags: cfg.UsePrecomputedPartitionTags,
		GroupShardedPubSubByNode:    cfg.GroupShardedPubSubByNode,
	})
}
