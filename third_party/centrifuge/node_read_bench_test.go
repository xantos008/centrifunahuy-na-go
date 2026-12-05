// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	benchmarkReadChannel  = "bench-hot-channel"
	benchmarkBackendDelay = 100 * time.Microsecond
)

type benchmarkReadBroker struct {
	*MemoryBroker
	calls *atomic.Int64
	delay time.Duration
}

func (b *benchmarkReadBroker) History(ch string, opts HistoryOptions) ([]*Publication, StreamPosition, error) {
	b.calls.Add(1)
	time.Sleep(b.delay)
	return b.MemoryBroker.History(ch, opts)
}

type benchmarkReadPresence struct {
	*MemoryPresenceManager
	calls *atomic.Int64
}

func (m *benchmarkReadPresence) Presence(ch string) (map[string]*ClientInfo, error) {
	m.calls.Add(1)
	time.Sleep(benchmarkBackendDelay)
	return m.MemoryPresenceManager.Presence(ch)
}

func (m *benchmarkReadPresence) PresenceStats(ch string) (PresenceStats, error) {
	m.calls.Add(1)
	time.Sleep(benchmarkBackendDelay)
	return m.MemoryPresenceManager.PresenceStats(ch)
}

// BenchmarkNodeReadSingleFlight measures overlapping requests for the same
// channel and query with a simulated 100µs backend delay.
func BenchmarkNodeReadSingleFlight(b *testing.B) {
	for _, operation := range []struct {
		name string
		read func(*Node) (bool, error)
	}{
		{"History", func(n *Node) (bool, error) {
			result, err := n.History(benchmarkReadChannel, WithLimit(1))
			return result.Offset == 1 && len(result.Publications) == 1, err
		}},
		{"Presence", func(n *Node) (bool, error) {
			result, err := n.Presence(benchmarkReadChannel)
			return len(result.Presence) == 1, err
		}},
		{"PresenceStats", func(n *Node) (bool, error) {
			result, err := n.PresenceStats(benchmarkReadChannel)
			return result.NumClients == 1 && result.NumUsers == 1, err
		}},
	} {
		b.Run(operation.name, func(b *testing.B) {
			for _, mode := range []struct {
				name    string
				enabled bool
			}{{"Disabled", false}, {"Enabled", true}} {
				b.Run(mode.name, func(b *testing.B) {
					n, err := New(Config{UseReadSingleFlight: mode.enabled})
					require.NoError(b, err)
					b.Cleanup(func() { require.NoError(b, n.Shutdown(context.Background())) })

					var calls atomic.Int64
					n.SetBroker(&benchmarkReadBroker{MemoryBroker: n.broker.(*MemoryBroker), calls: &calls, delay: benchmarkBackendDelay})
					n.SetPresenceManager(&benchmarkReadPresence{MemoryPresenceManager: n.presenceManager.(*MemoryPresenceManager), calls: &calls})
					require.NoError(b, n.Run())
					_, err = n.Publish(benchmarkReadChannel, []byte(`{}`), WithHistory(1, time.Minute))
					require.NoError(b, err)
					require.NoError(b, n.presenceManager.AddPresence(benchmarkReadChannel, "client", &ClientInfo{
						ClientID: "client",
						UserID:   "user",
					}))
					calls.Store(0)

					b.ReportAllocs()
					b.ResetTimer()
					b.RunParallel(func(pb *testing.PB) {
						for pb.Next() {
							valid, err := operation.read(n)
							if err != nil || !valid {
								b.Errorf("unexpected %s result, valid=%t, err=%v", operation.name, valid, err)
								return
							}
						}
					})
					b.StopTimer()
					backendCalls := calls.Load()
					if !mode.enabled {
						require.Equal(b, int64(b.N), backendCalls)
					}
					b.ReportMetric(float64(backendCalls)/float64(b.N), "backend_calls/op")
				})
			}
		})
	}
}

// BenchmarkNodeSharedPositionSync measures a batch of 32 clients checking the
// same channel once per position-check interval. A synthetic clock advances
// between batches so every batch includes a backend check in both modes.
func BenchmarkNodeSharedPositionSync(b *testing.B) {
	const checksPerBatch = 32
	const checkDelay = 40 * time.Second
	for _, mode := range []struct {
		name    string
		enabled bool
	}{{"Disabled", false}, {"Enabled", true}} {
		b.Run(mode.name, func(b *testing.B) {
			n, err := New(Config{
				ClientChannelPositionCheckDelay: checkDelay,
				ClientPresenceUpdateInterval:    time.Hour,
				GetChannelMediumOptions: func(string) ChannelMediumOptions {
					return ChannelMediumOptions{SharedPositionSync: mode.enabled}
				},
			})
			require.NoError(b, err)
			b.Cleanup(func() { require.NoError(b, n.Shutdown(context.Background())) })
			var calls atomic.Int64
			n.SetBroker(&benchmarkReadBroker{MemoryBroker: n.broker.(*MemoryBroker), calls: &calls})
			n.OnConnect(func(c *Client) {
				c.OnSubscribe(func(_ SubscribeEvent, cb SubscribeCallback) {
					cb(SubscribeReply{Options: SubscribeOptions{EnablePositioning: true}}, nil)
				})
			})
			require.NoError(b, n.Run())
			published, err := n.Publish(benchmarkReadChannel, []byte(`{}`), WithHistory(1, time.Minute))
			require.NoError(b, err)
			client := newTestClientV2(b, n, "user")
			connectClientV2(b, client)
			subscribeClientV2(b, client, benchmarkReadChannel)

			now := time.Now()
			if mode.enabled {
				lock := n.mediumLock(benchmarkReadChannel)
				lock.Lock()
				medium := n.mediumShard(benchmarkReadChannel)[benchmarkReadChannel]
				lock.Unlock()
				require.NotNil(b, medium)
				medium.nowFn = func() time.Time { return now }
			}
			calls.Store(0)

			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				now = now.Add(checkDelay)
				for range checksPerBatch {
					valid, err := n.checkPosition(benchmarkReadChannel, published.StreamPosition, 0, false)
					if err != nil || !valid {
						b.Fatalf("unexpected position check result, valid=%t, err=%v", valid, err)
					}
				}
			}
			b.StopTimer()
			backendCalls := calls.Load()
			expectedCalls := b.N * checksPerBatch
			if mode.enabled {
				expectedCalls = b.N
			}
			require.Equal(b, int64(expectedCalls), backendCalls)
			b.ReportMetric(float64(backendCalls)/float64(b.N), "backend_calls/op")
		})
	}
}
