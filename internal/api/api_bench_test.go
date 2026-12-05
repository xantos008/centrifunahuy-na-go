// Modified by the Cedrazeka authors, 2026. See NOTICE.

package api

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	. "github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"

	"github.com/stretchr/testify/require"
)

const apiBenchmarkRedisSocket = "CEDRAZEKA_BENCH_REDIS_SOCKET"

func benchmarkAPIBackends(b *testing.B, benchmark func(b *testing.B, socket string)) {
	b.Helper()
	b.Run("memory", func(b *testing.B) { benchmark(b, "") })
	b.Run("redis", func(b *testing.B) {
		socket := os.Getenv(apiBenchmarkRedisSocket)
		if socket == "" {
			b.Skip("set " + apiBenchmarkRedisSocket + " to a local Redis socket")
		}
		benchmark(b, socket)
	})
}

func benchExecutor(b *testing.B, socket string, observe func(centrifuge.LocalPublicationEvent)) *Executor {
	b.Helper()
	nodeConfig := centrifuge.Config{
		GetPublicationGrouping: func(string) (bool, time.Duration) { return false, 0 },
	}
	node, err := centrifuge.New(nodeConfig)
	require.NoError(b, err)
	if socket != "" {
		shard, err := centrifuge.NewRedisShard(node, centrifuge.RedisShardConfig{Address: "unix://" + socket})
		require.NoError(b, err)
		b.Cleanup(shard.Close)
		broker, err := centrifuge.NewRedisBroker(node, centrifuge.RedisBrokerConfig{
			Prefix: "cedrazeka-api-benchmark", Shards: []*centrifuge.RedisShard{shard},
		})
		require.NoError(b, err)
		node.SetBroker(broker)
	}
	if observe != nil {
		node.OnLocalPublication(observe)
	}
	require.NoError(b, node.Run())
	b.Cleanup(func() { _ = node.Shutdown(context.Background()) })
	cfgContainer, err := config.NewContainer(config.DefaultConfig())
	require.NoError(b, err)
	return NewExecutor(node, cfgContainer, &testSurveyCaller{}, ExecutorConfig{Protocol: "test"})
}

func BenchmarkAPIPublish(b *testing.B) {
	benchmarkAPIBackends(b, func(b *testing.B, socket string) {
		b.Run("serial", func(b *testing.B) {
			e := benchExecutor(b, socket, nil)
			ctx := context.Background()
			cmd := &PublishRequest{Channel: "test", Data: []byte(`{"k":"v"}`)}
			b.ReportAllocs()
			for b.Loop() {
				resp := e.Publish(ctx, cmd)
				if resp.Error != nil {
					b.Fatal(resp.Error)
				}
			}
		})
		b.Run("parallel", func(b *testing.B) {
			e := benchExecutor(b, socket, nil)
			ctx := context.Background()
			cmd := &PublishRequest{Channel: "test", Data: []byte(`{"k":"v"}`)}
			var latencies apiBenchmarkLatencies
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					start := time.Now()
					resp := e.Publish(ctx, cmd)
					latencies.record(time.Since(start))
					if resp.Error != nil {
						b.Error(resp.Error)
					}
				}
			})
			b.StopTimer()
			latencies.report(b, "reply")
		})
	})
}

func BenchmarkAPIBroadcast(b *testing.B) {
	benchmarkAPIBackends(b, func(b *testing.B, socket string) {
		for _, numChannels := range []int{10, 100} {
			b.Run("channels="+strconv.Itoa(numChannels), func(b *testing.B) {
				e := benchExecutor(b, socket, nil)
				channels := make([]string, numChannels)
				for i := range channels {
					channels[i] = "channel" + strconv.Itoa(i)
				}
				cmd := &BroadcastRequest{Channels: channels, Data: []byte(`{"k":"v"}`)}
				ctx := context.Background()
				b.ReportAllocs()
				for b.Loop() {
					resp := e.Broadcast(ctx, cmd)
					if resp.Error != nil {
						b.Fatal(resp.Error)
					}
					for _, outcome := range resp.Result.Responses {
						if outcome.Error != nil {
							b.Fatal(outcome.Error)
						}
					}
				}
			})
		}
	})
}

func BenchmarkAPIBatch(b *testing.B) {
	benchmarkAPIBackends(b, func(b *testing.B, socket string) {
		for _, parallel := range []bool{false, true} {
			b.Run("parallel="+strconv.FormatBool(parallel), func(b *testing.B) {
				e := benchExecutor(b, socket, nil)
				commands := make([]*Command, 10)
				for i := range commands {
					commands[i] = &Command{Publish: &PublishRequest{Channel: "channel" + strconv.Itoa(i), Data: []byte(`{"k":"v"}`)}}
				}
				cmd := &BatchRequest{Commands: commands, Parallel: parallel}
				ctx := context.Background()
				b.ReportAllocs()
				for b.Loop() {
					resp := e.Batch(ctx, cmd)
					for _, reply := range resp.Replies {
						if reply.Error != nil {
							b.Fatal(reply.Error)
						}
					}
				}
			})
		}
	})
}

func BenchmarkAPIBatchSlowRPC(b *testing.B) {
	benchmarkAPIBackends(b, func(b *testing.B, socket string) {
		const stall = 5 * time.Millisecond
		origin := time.Now()
		var published atomic.Int64
		e := benchExecutor(b, socket, func(centrifuge.LocalPublicationEvent) {
			published.Store(int64(time.Since(origin)))
		})
		e.SetRPCExtension("slow", func(context.Context, Raw) (Raw, error) {
			time.Sleep(stall)
			return Raw(`{}`), nil
		})
		cmd := &BatchRequest{Parallel: true, Commands: []*Command{
			{Rpc: &RPCRequest{Method: "slow"}},
			{Publish: &PublishRequest{Channel: "test", Data: []byte(`{"k":"v"}`)}},
		}}
		var latencies apiBenchmarkLatencies
		b.ReportAllocs()
		for b.Loop() {
			start := time.Since(origin)
			resp := e.Batch(context.Background(), cmd)
			for _, reply := range resp.Replies {
				if reply.Error != nil {
					b.Fatal(reply.Error)
				}
			}
			latency := time.Duration(published.Load()) - start
			if latency < 0 {
				b.Fatal("publication observer was not called")
			}
			latencies.record(latency)
		}
		latencies.report(b, "publish")
	})
}

type apiBenchmarkLatencies struct {
	next    atomic.Uint64
	samples [4096]atomic.Int64
}

func (l *apiBenchmarkLatencies) record(d time.Duration) {
	index := l.next.Add(1) - 1
	l.samples[index%uint64(len(l.samples))].Store(int64(d))
}

func (l *apiBenchmarkLatencies) report(b *testing.B, prefix string) {
	n := min(l.next.Load(), uint64(len(l.samples)))
	if n == 0 {
		return
	}
	samples := make([]int64, n)
	for i := range samples {
		samples[i] = l.samples[i].Load()
	}
	slices.Sort(samples)
	for _, percentile := range []uint64{50, 95, 99} {
		index := (percentile*n+99)/100 - 1
		b.ReportMetric(float64(samples[index]), fmt.Sprintf("%s-p%d-ns", prefix, percentile))
	}
}
