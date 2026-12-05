//go:build integration

// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRedisTopologyClusterReplicaRefresh(t *testing.T) {
	redisTopologyEnabled(t)
	nodes := redisTopologyCluster(t)
	seed := nodes[0]
	shards, ok := seed.shards(t)
	require.True(t, ok)

	const channel = "replica-refresh"
	slot, err := strconv.Atoi(seed.must(t, "CLUSTER", "KEYSLOT", channel))
	require.NoError(t, err)
	original := redisTopologySlotOwner(shards, slot)
	var other redisTopologyShard
	for _, shard := range shards {
		if shard.primary != original.primary {
			other = shard
			break
		}
	}
	require.NotZero(t, original.replica)
	require.NotZero(t, other.replica)

	cfg := fmt.Sprintf(`{
		"http_server":{"address":"127.0.0.1"},
		"usage_stats":{"disabled":true},
		"client":{"token":{"hmac_secret_key":"secret"}},
		"http_api":{"key":"api-key"},
		"channel":{"without_namespace":{"allow_subscribe_for_client":true,"presence":true}},
		"presence_manager":{"enabled":true,"type":"redis","redis":{
			"address":[%q],"replica_client":{"enabled":true},
			"presence_hash_field_ttl":true,"presence_read_from_replica":true
		}}
	}`, seed.addr())
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	addr, client := httpAddr(t, a), testHTTPClient(t)
	ws := namedEngineConnect(t, addr)
	namedEngineSubscribe(t, ws, 2, channel, "")

	body := fmt.Sprintf(`{"channel":%q}`, channel)
	readCalls := func(node redisTopologyNode) int {
		return redisTopologyCommandCalls(t, node, "evalsha_ro") + redisTopologyCommandCalls(t, node, "eval_ro")
	}
	require.Eventually(t, func() bool {
		reply := namedEngineAPI(t, client, addr, "presence", body)
		return reply.Error == nil && len(reply.Result.Presence) == 1
	}, 10*time.Second, 100*time.Millisecond)
	require.Positive(t, readCalls(original.replica))
	require.Zero(t, readCalls(original.primary))

	// Exchange healthy replicas between two primaries, leaving every slot
	// and every primary in place. No presence call can drive MOVED refresh
	// while we wait for the replica client to rediscover its read target.
	require.Equal(t, "OK", original.replica.must(t, "CLUSTER", "REPLICATE", other.primary.must(t, "CLUSTER", "MYID")))
	require.Equal(t, "OK", other.replica.must(t, "CLUSTER", "REPLICATE", original.primary.must(t, "CLUSTER", "MYID")))
	for _, node := range nodes {
		require.Eventually(t, func() bool {
			current, ok := node.shards(t)
			return ok && redisTopologySlotOwner(current, slot).replica == other.replica
		}, 20*time.Second, 100*time.Millisecond)
	}
	redisTopologyServingCluster(t, nodes)
	topologyChecks := func() int {
		var count int
		for _, node := range nodes {
			count += redisTopologyCommandCalls(t, node, "cluster|slots") + redisTopologyCommandCalls(t, node, "cluster|shards")
		}
		return count
	}
	before := topologyChecks()
	require.Eventually(t, func() bool { return topologyChecks() > before }, 15*time.Second, 100*time.Millisecond)

	beforeReplacement := readCalls(other.replica)
	beforeOriginal := readCalls(original.replica)
	reply := namedEngineAPI(t, client, addr, "presence", body)
	require.Nil(t, reply.Error)
	require.Len(t, reply.Result.Presence, 1)
	require.Greater(t, readCalls(other.replica), beforeReplacement)
	require.Equal(t, beforeOriginal, readCalls(original.replica))
	require.Zero(t, readCalls(original.primary))
}
