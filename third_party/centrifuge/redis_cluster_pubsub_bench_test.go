//go:build integration

package centrifuge

import (
	"context"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// BenchmarkRedisClusterPubSub measures live broker delivery on the isolated
// three-primary library fixture. Use a fixed -benchtime (for example 20000x)
// so every configuration publishes the same number of messages.
func BenchmarkRedisClusterPubSub(b *testing.B) {
	for _, grouping := range []struct {
		name    string
		enabled bool
	}{{name: "Partition"}, {name: "Grouped", enabled: true}} {
		b.Run(grouping.name, func(b *testing.B) {
			b.Run("Stream", func(b *testing.B) { benchmarkRedisClusterPubSub(b, grouping.enabled, false) })
			b.Run("Map", func(b *testing.B) { benchmarkRedisClusterPubSub(b, grouping.enabled, true) })
		})
	}
}

func benchmarkRedisClusterPubSub(b *testing.B, grouped, useMap bool) {
	const partitions = 128
	addresses := []string{"127.0.0.1:7001", "127.0.0.1:7002", "127.0.0.1:7003"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	node, err := New(Config{Map: MapConfig{
		GetMapChannelOptions: func(string) MapChannelOptions {
			return MapChannelOptions{
				Mode:       MapModeRecoverable,
				StreamSize: 64,
				StreamTTL:  time.Minute,
				MetaTTL:    time.Minute,
				KeyTTL:     time.Minute,
			}
		},
	}})
	require.NoError(b, err)
	shard, err := NewRedisShard(node, RedisShardConfig{ClusterAddresses: addresses})
	require.NoError(b, err)
	defer shard.Close()

	type delivery struct {
		channel  string
		sequence uint64
	}
	deliveries := make(chan delivery, 1)
	handler := &testBrokerEventHandler{
		HandlePublicationFunc: func(channel string, pub *Publication, _ StreamPosition, _ bool, _ *Publication) error {
			select {
			case deliveries <- delivery{channel: channel, sequence: binary.LittleEndian.Uint64(pub.Data)}:
			case <-ctx.Done():
			}
			return nil
		},
	}
	prefix := getUniquePrefix()
	var subscribe func(...string) error
	var publish func(string, []byte) error
	if useMap {
		broker, err := NewRedisMapBroker(node, RedisMapBrokerConfig{
			Prefix:                      prefix,
			Shards:                      []*RedisShard{shard},
			NumShardedPubSubPartitions:  partitions,
			UsePrecomputedPartitionTags: true,
			GroupShardedPubSubByNode:    grouped,
			CleanupInterval:             -1,
		})
		require.NoError(b, err)
		defer func() { _ = broker.Close(context.Background()) }()
		require.NoError(b, broker.RegisterEventHandler(handler))
		subscribe = broker.Subscribe
		publish = func(channel string, data []byte) error {
			_, err := broker.Publish(ctx, channel, "entry", MapPublishOptions{Data: data})
			return err
		}
	} else {
		broker, err := NewRedisBroker(node, RedisBrokerConfig{
			Prefix:                      prefix,
			Shards:                      []*RedisShard{shard},
			NumShardedPubSubPartitions:  partitions,
			UsePrecomputedPartitionTags: true,
			GroupShardedPubSubByNode:    grouped,
		})
		require.NoError(b, err)
		defer func() { _ = broker.Close(context.Background()) }()
		require.NoError(b, broker.RegisterBrokerEventHandler(handler))
		subscribe = broker.Subscribe
		publish = func(channel string, data []byte) error {
			_, err := broker.Publish(channel, data, PublishOptions{HistorySize: 64, HistoryTTL: time.Minute})
			return err
		}
	}

	channels := make([]string, partitions)
	for i, unfilled := 0, len(channels); unfilled > 0; i++ {
		channel := "bench-" + strconv.Itoa(i)
		partition := consistentIndex(channel, partitions)
		if channels[partition] == "" {
			channels[partition] = channel
			unfilled--
		}
	}
	require.NoError(b, subscribe(channels...))

	var payload [128]byte
	exchange := func(i int) {
		channel := channels[i%len(channels)]
		sequence := uint64(i)
		binary.LittleEndian.PutUint64(payload[:], sequence)
		if err := publish(channel, payload[:]); err != nil {
			b.Fatal(err)
		}
		select {
		case got := <-deliveries:
			if got.channel != channel || got.sequence != sequence {
				b.Fatalf("got delivery %+v, want channel %s with sequence %d", got, channel, sequence)
			}
		case <-ctx.Done():
			b.Fatalf("waiting for %s publication %d: %v", channel, sequence, ctx.Err())
		}
	}
	const warmup = 4 * partitions
	for i := 0; i < warmup; i++ {
		exchange(i)
	}
	connections := 0
	for _, addr := range addresses {
		listing, err := probeTestRedisDo(b, addr, "CLIENT", "LIST").ToString()
		require.NoError(b, err)
		for _, line := range strings.Split(listing, "\n") {
			for _, field := range strings.Fields(line) {
				if count, ok := strings.CutPrefix(field, "ssub="); ok && count != "0" {
					connections++
					break
				}
			}
		}
	}
	if connections == 0 {
		b.Fatal("Redis CLIENT LIST reported no sharded Pub/Sub connections after warm-up")
	}

	latencies := make([]time.Duration, b.N)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		start := time.Now()
		exchange(warmup + i)
		latencies[i] = time.Since(start)
	}
	b.StopTimer()
	slices.Sort(latencies)
	b.ReportMetric(float64(latencies[(len(latencies)*99+99)/100-1].Nanoseconds()), "ns/p99")
	b.ReportMetric(float64(connections), "shard-conns")
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "deliveries/s")
}
