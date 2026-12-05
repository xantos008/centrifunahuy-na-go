//go:build integration

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package centrifuge

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testRedisPublicationGrouping(t *testing.T, b *RedisBroker) {
	const ch = "grouped"
	bad := "grouped-bad"
	shard := b.getShard(ch).shard
	if b.useShardedPubSub(shard) {
		partitions := b.config.NumShardedPubSubPartitions
		for i := 0; consistentIndex(bad, partitions) != consistentIndex(ch, partitions); i++ {
			bad = fmt.Sprintf("grouped-bad-%d", i)
		}
	}
	client := b.getShard(bad).shard.client
	meta := string(b.historyMetaKey(b.getShard(bad).shard, bad))
	require.NoError(t, client.Do(t.Context(), client.B().Set().Key(meta).Value("wrong type").Build()).Error())

	item := func(channel, data string, opts PublishOptions) BrokerPublication {
		return BrokerPublication{Channel: channel, Data: []byte(data), Options: opts}
	}
	history := PublishOptions{HistorySize: 128, HistoryTTL: time.Minute}
	first := history
	first.IdempotencyKey = "first-publication"
	first.Version = 1
	first.UseDelta = true
	second := history
	second.UseDelta = true
	items := []BrokerPublication{
		item(ch, "plain", PublishOptions{UseDelta: true}),
		item(ch, "one", first),
		item(bad, "bad", history),
		item(ch, "second", second),
	}
	if !b.config.UseLists {
		items = append(items, item(ch, "duplicate", first))
		old := first
		old.IdempotencyKey = ""
		items = append(items, item(ch, "old-version", old))
	}
	if shard.isCluster && !b.useShardedPubSub(shard) {
		items = append(items, item("}invalid", "invalid", history))
	}
	realStart := len(items)
	for i := range redisPublicationBatchLimit {
		items = append(items, item(ch, fmt.Sprintf("item-%d", i), history))
	}

	results := make([]BrokerPublicationResult, len(items))
	b.publishMany(items, results)
	require.NoError(t, results[0].Err)
	require.Zero(t, results[0].Result.Offset)
	require.NoError(t, results[1].Err)
	require.EqualValues(t, 1, results[1].Result.Offset)
	require.ErrorContains(t, results[2].Err, "WRONGTYPE")
	require.NoError(t, results[3].Err)
	require.EqualValues(t, 2, results[3].Result.Offset)
	if !b.config.UseLists {
		require.NoError(t, results[4].Err)
		require.Equal(t, SuppressReasonIdempotency, results[4].Result.SuppressReason)
		require.EqualValues(t, 1, results[4].Result.Offset)
		require.NoError(t, results[5].Err)
		require.Equal(t, SuppressReasonVersion, results[5].Result.SuppressReason)
		require.EqualValues(t, 2, results[5].Result.Offset)
	}
	if shard.isCluster && !b.useShardedPubSub(shard) {
		require.ErrorIs(t, results[realStart-1].Err, ErrorBadRequest)
	}
	for i, result := range results[realStart:] {
		require.NoError(t, result.Err)
		require.EqualValues(t, i+3, result.Result.Offset)
		require.Equal(t, results[1].Result.Epoch, result.Result.Epoch)
	}
	pubs, _, err := b.History(ch, HistoryOptions{Filter: HistoryFilter{Limit: -1}})
	require.NoError(t, err)
	require.Len(t, pubs, 2+redisPublicationBatchLimit)
	require.Equal(t, "one", string(pubs[0].Data))
	require.Equal(t, "second", string(pubs[1].Data))
	for i, pub := range pubs[2:] {
		require.Equal(t, fmt.Sprintf("item-%d", i), string(pub.Data))
	}
}

func BenchmarkRedisPublicationGrouping(b *testing.B) {
	node := benchNode(b)
	broker := newTestRedisBroker(b, node, true, false, 6379)
	b.Cleanup(func() {
		_ = node.Shutdown(b.Context())
		stopRedisBroker(broker)
	})
	for _, workload := range []struct {
		name string
		opts PublishOptions
	}{
		{name: "plain"},
		{name: "history", opts: PublishOptions{HistorySize: 64, HistoryTTL: time.Minute}},
	} {
		items := make([]BrokerPublication, redisPublicationBatchLimit)
		for i := range items {
			items[i] = BrokerPublication{Channel: "grouped-" + workload.name, Data: testPublicationData(), Options: workload.opts}
		}
		b.Run(workload.name+"/single", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, item := range items {
					if _, err := broker.Publish(item.Channel, item.Data, item.Options); err != nil {
						b.Fatal(err)
					}
				}
			}
			b.ReportMetric(float64(b.N*len(items))/b.Elapsed().Seconds(), "publications/s")
		})
		b.Run(workload.name+"/grouped", func(b *testing.B) {
			b.ReportAllocs()
			results := make([]BrokerPublicationResult, len(items))
			for b.Loop() {
				broker.publishMany(items, results)
				for _, result := range results {
					if result.Err != nil {
						b.Fatal(result.Err)
					}
				}
			}
			b.ReportMetric(float64(b.N*len(items))/b.Elapsed().Seconds(), "publications/s")
		})
	}
}
