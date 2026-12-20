//go:build redis_history_replay && integration

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package centrifuge

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWarmBroadcastDeliveryControl(t *testing.T) {
	for _, forceRESP2 := range []bool{false, true} {
		name := "RESP3"
		if forceRESP2 {
			name = "RESP2"
		}
		t.Run(name, func(t *testing.T) {
			shardFixture := startHistoryReplayRedis(t)
			config := shardFixture.config
			config.ForceRESP2 = forceRESP2
			node, redis := newRedisBroadcastRecorder(t, config)
			testWarmBroadcastDeliveryControl(t, node, redis)
			redis.take()
			testRedisStreamBroadcastLostReply(t, node, redis)
		})
	}
}

func testWarmBroadcastDeliveryControl(t *testing.T, node *Node, redis *redisBroadcastRecorder) {
	t.Helper()
	const channels, retained, warmup, delivered, broken = 128, 20, 21, 3, 64
	transport := newTestTransport(func() {})
	transport.setProtocolVersion(ProtocolVersion2)
	transport.setProtocolType(ProtocolTypeProtobuf)
	transport.sink = make(chan []byte, 1024)
	client := newTestClientCustomTransport(t, t.Context(), node, transport, "warm-delivery")
	connectClientV2(t, client)

	items := make([]BrokerPublication, channels)
	indexes := make([]int, channels)
	epochs := make([]string, channels)
	options := PublishOptions{
		HistorySize: retained, HistoryTTL: time.Minute, HistoryMetaTTL: 2 * time.Minute,
	}
	for i := range items {
		items[i] = BrokerPublication{Channel: fmt.Sprintf("warm-%03d", i), Options: options}
		indexes[i] = i
	}
	broker := node.getBroker(items[0].Channel).(*RedisBroker)
	shard := broker.getShard(items[0].Channel).shard
	keyPairs := make([][2]string, channels)
	for i, item := range items {
		keyPairs[i] = [2]string{
			string(broker.historyStreamKey(shard, item.Channel)),
			string(broker.historyMetaKey(shard, item.Channel)),
		}
	}
	payload := func(offset int) []byte {
		return []byte(fmt.Sprintf("%04d%s", offset, strings.Repeat("x", 252)))
	}
	publish := func(offset int) []BrokerPublicationResult {
		t.Helper()
		data := payload(offset)
		var keys, args []string
		var encoder redisBroadcastEncoder
		// Fix the publication time so every call, including the WRONGTYPE
		// batch, exercises the shared-argument path under test.
		message, err := encoder.marshal(data, options, 1700000000000+int64(offset))
		require.NoError(t, err)
		for i := range items {
			items[i].Data = data
			prepared, err := broker.prepareRedisPublication(shard, items[i].Channel, data, options, nil)
			require.NoError(t, err)
			prepared.args[0] = message
			keys = append(keys, prepared.keys...)
			args = append(args, prepared.args...)
		}
		results := make([]BrokerPublicationResult, channels)
		sendRedisHistoryBroadcast(redis, keys, args, results)
		requests := requireRedisBroadcastRequests(t, redis, []int{1})
		require.Equal(t, "EVAL", requests[0].command)
		require.Equal(t, 3*channels, requests[0].keys)
		require.Equal(t, 9+2*channels, requests[0].args)
		return results
	}
	for offset := 1; offset <= warmup+delivered; offset++ {
		results := publish(offset)
		for i, result := range results {
			require.NoError(t, result.Err, "offset %d channel %d", offset, i)
			require.EqualValues(t, offset, result.Result.Offset, "channel %d", i)
			if offset == 1 {
				require.NotEmpty(t, result.Result.Epoch, "channel %d", i)
				epochs[i] = result.Result.Epoch
			}
			require.Equal(t, epochs[i], result.Result.Epoch, "channel %d", i)
		}
		switch {
		case offset == warmup:
			for i, item := range items {
				require.NoError(t, client.Subscribe(item.Channel))
				for _, key := range keyPairs[i] {
					isSet, err := redis.Do(t.Context(), redis.B().Expire().Key(key).Seconds(10).Build()).AsBool()
					require.NoError(t, err)
					require.True(t, isSet, "expire %s", key)
				}
			}
		case offset > warmup:
			requireRedisBroadcastDelivery(t, transport.sink, items, results, indexes)
		}
	}
	for i, item := range items {
		for j, key := range keyPairs[i] {
			want := options.HistoryTTL
			if j == 1 {
				want = options.HistoryMetaTTL
			}
			ms, err := redis.Do(t.Context(), redis.B().Pttl().Key(key).Build()).AsInt64()
			require.NoError(t, err)
			require.Greater(t, ms, (want - 5*time.Second).Milliseconds(), "PTTL of %s", key)
			require.LessOrEqual(t, ms, want.Milliseconds(), "PTTL of %s", key)
		}
		stored, err := node.History(item.Channel, WithLimit(-1))
		require.NoError(t, err)
		require.Equal(t, StreamPosition{Offset: warmup + delivered, Epoch: epochs[i]}, stored.StreamPosition)
		require.Len(t, stored.Publications, retained, "channel %d", i)
		for j, publication := range stored.Publications {
			want := warmup + delivered - retained + j + 1
			require.EqualValues(t, want, publication.Offset, "channel %d", i)
			require.Equal(t, payload(want), publication.Data, "channel %d offset %d", i, want)
		}
	}
	redis.take()

	require.NoError(t, redis.Do(t.Context(), redis.B().Set().Key(keyPairs[broken][0]).Value("wrong type").Build()).Error())
	offset := warmup + delivered + 1
	results := publish(offset)
	for i, result := range results {
		if i == broken {
			require.ErrorContains(t, result.Err, "WRONGTYPE")
			require.Equal(t, PublishResult{}, result.Result)
			continue
		}
		require.NoError(t, result.Err, "channel %d", i)
		require.Equal(t, StreamPosition{Offset: uint64(offset), Epoch: epochs[i]}, result.Result.StreamPosition)
	}
	requireRedisBroadcastDelivery(t, transport.sink, items, results, append(indexes[:broken:broken], indexes[broken+1:]...))
	metaOffset, err := redis.Do(t.Context(), redis.B().Hget().Key(keyPairs[broken][1]).Field("s").Build()).AsInt64()
	require.NoError(t, err)
	require.EqualValues(t, offset, metaOffset, "wrong-type stream metadata must advance only once")
	t.Logf("%d warmed channels, %d healthy live deliveries, %d stored records, %d refreshed TTLs, 1 isolated WRONGTYPE",
		channels, channels*(delivered+1)-1, channels*retained, channels*2)
}
