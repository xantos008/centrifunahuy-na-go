//go:build integration

// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"testing"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
)

// BenchmarkRedisMapCache compares cached reads with the existing Redis path.
// Each cold read alternates between two seeded channels with a one-channel cache.
func BenchmarkRedisMapCache(b *testing.B) {
	redisTopologyEnabled(b)
	redis := redisTopologyPorts(b, 1)[0]
	redis.start(b, false)
	for _, mode := range []struct {
		name  string
		cache string
	}{
		{name: "disabled"},
		{name: "enabled", cache: `,"cache":{"enabled":true,"max_channels":1,"sync_interval":"1h","idle_timeout":"-1s"}`},
	} {
		b.Run(mode.name, func(b *testing.B) {
			for _, workload := range []string{"hot-state", "cold-state", "hot-stream"} {
				b.Run(workload, func(b *testing.B) {
					benchmarkRedisMapCache(b, redis, mode.cache, workload)
				})
			}
		})
	}
}

func benchmarkRedisMapCache(b *testing.B, redis redisTopologyNode, cache, workload string) {
	b.Helper()
	cfg := mapCacheConfig(fmt.Sprintf(`"type":"redis","redis":{"address":%q,"prefix":%q}%s`, redis.addr(), b.Name(), cache))
	node := startMapCacheApp(b, cfg).node
	ctx := b.Context()
	channels := [...]string{"map:one", "map:two"}
	const keys = 64
	const catchup = 16
	var top centrifuge.StreamPosition
	for _, channel := range channels {
		for i := range keys {
			result, err := node.MapPublish(ctx, channel, fmt.Sprintf("key-%03d", i), centrifuge.MapPublishOptions{
				Data: []byte(`{"x":1234,"y":5678,"updated_at":1796428800}`),
			})
			require.NoError(b, err)
			if channel == channels[0] {
				top = result.Position
			}
		}
	}
	stateOptions := centrifuge.MapReadStateOptions{Limit: -1, AllowCached: true}
	streamOptions := centrifuge.MapReadStreamOptions{
		AllowCached: true,
		Filter: centrifuge.StreamFilter{
			Limit: catchup,
			Since: &centrifuge.StreamPosition{Epoch: top.Epoch, Offset: top.Offset - catchup},
		},
	}
	redisReadCommands := func() int {
		return redisTopologyCommandCalls(b, redis, "evalsha") +
			redisTopologyCommandCalls(b, redis, "evalsha_ro") +
			redisTopologyCommandCalls(b, redis, "eval") +
			redisTopologyCommandCalls(b, redis, "eval_ro")
	}

	// Prime scripts and the chosen cache entry before collecting measurements.
	state, err := node.MapStateRead(ctx, channels[0], stateOptions)
	require.NoError(b, err)
	require.Len(b, state.Publications, keys)
	stream, err := node.MapStreamRead(ctx, channels[0], streamOptions)
	require.NoError(b, err)
	require.Len(b, stream.Publications, catchup)
	before := redisReadCommands()
	b.ReportAllocs()
	switch workload {
	case "cold-state":
		i := 1
		for b.Loop() {
			state, err := node.MapStateRead(ctx, channels[i], stateOptions)
			if err != nil || len(state.Publications) != keys {
				b.Fatalf("MapStateRead(%s) returned %d entries and error %v, want %d entries", channels[i], len(state.Publications), err, keys)
			}
			i = 1 - i
		}
	case "hot-state":
		for b.Loop() {
			state, err := node.MapStateRead(ctx, channels[0], stateOptions)
			if err != nil || len(state.Publications) != keys {
				b.Fatalf("MapStateRead(%s) returned %d entries and error %v, want %d entries", channels[0], len(state.Publications), err, keys)
			}
		}
	case "hot-stream":
		for b.Loop() {
			stream, err := node.MapStreamRead(ctx, channels[0], streamOptions)
			if err != nil || len(stream.Publications) != catchup {
				b.Fatalf("MapStreamRead(%s) returned %d publications and error %v, want %d publications", channels[0], len(stream.Publications), err, catchup)
			}
		}
	}
	b.ReportMetric(float64(redisReadCommands()-before)/float64(b.N), "redis-scripts/op")
}
