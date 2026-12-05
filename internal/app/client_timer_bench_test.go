// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/pro/processstats"
)

const idleFleetPingInterval = time.Second

func BenchmarkClientPeriodicEventsIdleFleet(b *testing.B) {
	const fleetSize = 10000
	for _, batched := range []bool{false, true} {
		b.Run("batched="+strconv.FormatBool(batched), func(b *testing.B) {
			cfg := centrifuge.Config{
				Metrics: centrifuge.MetricsConfig{RegistererGatherer: prometheus.NewRegistry()},
			}
			if batched {
				scheduler := newClientTimerScheduler()
				b.Cleanup(scheduler.stop)
				cfg.ClientTimerScheduler = scheduler
			}
			node, err := centrifuge.New(cfg)
			require.NoError(b, err)
			require.NoError(b, node.Run())
			b.Cleanup(func() { require.NoError(b, node.Shutdown(context.WithoutCancel(b.Context()))) })
			node.OnConnecting(func(_ context.Context, event centrifuge.ConnectEvent) (centrifuge.ConnectReply, error) {
				return centrifuge.ConnectReply{Credentials: &centrifuge.Credentials{UserID: event.Token}}, nil
			})

			pings := make([]fleetPingSample, fleetSize)
			transports := make([]*timerTestTransport, fleetSize)
			initialCounts := make([]int64, fleetSize)
			for i := range transports {
				transport := &timerTestTransport{
					pingInterval: idleFleetPingInterval,
					pongTimeout:  idleFleetPingInterval / 2,
					observePing:  pings[i].record,
				}
				connectTimerTestClient(b, node, transport, strconv.Itoa(i))
				transports[i] = transport
			}
			// Give early clients time to reach steady state after the last connect.
			time.Sleep(3 * idleFleetPingInterval)
			for i, transport := range transports {
				initialCounts[i] = transport.pings.Load()
			}
			var startAlloc, endAlloc runtime.MemStats
			runtime.ReadMemStats(&startAlloc)
			sampler := processstats.New()
			_ = sampler.NodeData()
			window := time.NewTicker(time.Second)
			defer window.Stop()
			b.ReportAllocs()
			start := time.Now()
			for b.Loop() {
				<-window.C
			}
			elapsed := time.Since(start)
			cpu, _, cpuOK := processstats.Decode(sampler.NodeData())
			runtime.ReadMemStats(&endAlloc)
			var count int64
			var delay []time.Duration
			for i, transport := range transports {
				seen := transport.pings.Load() - initialCounts[i]
				require.Positive(b, seen)
				require.Zero(b, transport.disconnect.Load())
				count += seen
				pings[i].mu.Lock()
				delay = append(delay, pings[i].delays[:min(pings[i].count, len(pings[i].delays))]...)
				pings[i].mu.Unlock()
			}
			slices.Sort(delay)
			require.NotEmpty(b, delay)
			b.ReportMetric(float64(delay[len(delay)*95/100])/float64(time.Millisecond), "p95-ping-delay-ms")
			b.ReportMetric(float64(delay[len(delay)*99/100])/float64(time.Millisecond), "p99-ping-delay-ms")
			b.ReportMetric(float64(count)/elapsed.Seconds(), "pings/s")
			b.ReportMetric(float64(endAlloc.Mallocs-startAlloc.Mallocs)/float64(count), "allocs/ping")
			b.ReportMetric(float64(endAlloc.TotalAlloc-startAlloc.TotalAlloc)/float64(count), "B/ping")
			if cpuOK {
				b.ReportMetric(cpu, "process-cpu-%")
			}
		})
	}
}

type fleetPingSample struct {
	mu     sync.Mutex
	last   time.Time
	delays [8]time.Duration
	count  int
}

func (s *fleetPingSample) record(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.last.IsZero() {
		s.delays[s.count%len(s.delays)] = now.Sub(s.last) - idleFleetPingInterval
		s.count++
	}
	s.last = now
}
