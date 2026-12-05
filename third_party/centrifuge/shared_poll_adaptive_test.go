// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"context"
	"math"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func testAdaptiveSharedPollWorker(t *testing.T) {
	const base = 100 * time.Millisecond
	const ceiling = 3 * base
	require.Equal(t, base, nextSharedPollInterval(base, ceiling, base, base/2))
	require.Equal(t, ceiling, nextSharedPollInterval(base, ceiling, ceiling, time.Duration(math.MaxInt64)))
	require.Equal(t, time.Nanosecond, nextSharedPollInterval(1, 3, 2, 0))

	// Two batches spend half the effective interval in intentional spread.
	// Only the second batch does work, so its latency determines utilization.
	synctest.Test(t, func(t *testing.T) {
		const channel = "poll:adaptive"
		node, err := New(Config{})
		require.NoError(t, err)
		node.keyedManager.getOrCreateChannel(channel, keyedChannelOptions{})
		starts := make(chan time.Time, 1)
		var cycle int
		node.OnSharedPoll(func(_ context.Context, event SharedPollEvent) (SharedPollResult, error) {
			if event.Items[0].Key == "a" {
				starts <- time.Now()
			} else {
				cycle++
				switch cycle {
				case 1:
					time.Sleep(120 * time.Millisecond)
				case 2:
					time.Sleep(150 * time.Millisecond)
				}
			}
			return SharedPollResult{}, nil
		})
		ctx, cancel := context.WithCancel(context.Background())
		manager := newSharedPollManager(node)
		state := &sharedPollChannelState{
			opts:      SharedPollChannelOptions{RefreshInterval: base, BackpressureMaxInterval: ceiling, RefreshBatchSize: 1},
			itemIndex: map[string]*sharedPollTrackedEntry{"a": {}, "b": {}},
		}
		manager.wg.Add(1)
		go state.runRefreshWorker(ctx, node, channel, 0, manager)
		defer func() { cancel(); manager.wg.Wait() }()

		previous := <-starts
		for _, expected := range []time.Duration{
			2 * base, ceiling, 225 * time.Millisecond, 168750 * time.Microsecond,
			126562500 * time.Nanosecond, base, base,
		} {
			next := <-starts
			require.Equal(t, expected, next.Sub(previous))
			previous = next
		}
	})
}

// A long delay cannot accumulate an unlimited set of pending keys.
func testSharedPollNotificationBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const channel = "poll:burst"
		node, err := New(Config{})
		require.NoError(t, err)
		node.keyedManager.getOrCreateChannel(channel, keyedChannelOptions{})
		calls := make(chan int, 1)
		node.OnSharedPoll(func(_ context.Context, e SharedPollEvent) (SharedPollResult, error) {
			calls <- len(e.Items)
			return SharedPollResult{}, nil
		})
		manager := newSharedPollManager(node)
		state := &sharedPollChannelState{
			opts:      SharedPollChannelOptions{RefreshInterval: 2 * time.Hour, NotificationBatchMaxDelay: time.Hour},
			itemIndex: make(map[string]*sharedPollTrackedEntry), notifCh: make(chan string, notifChCapacity),
		}
		manager.channels[channel] = state
		for i := range notifChCapacity {
			key := strconv.Itoa(i)
			state.itemIndex[key] = &sharedPollTrackedEntry{}
			manager.notify(channel, "untracked")
			manager.notify(channel, key)
		}
		ctx, cancel := context.WithCancel(context.Background())
		manager.wg.Add(1)
		go state.runRefreshWorker(ctx, node, channel, 0, manager)
		defer func() { cancel(); manager.wg.Wait() }()
		start := time.Now()
		require.Equal(t, notifChCapacity, <-calls)
		require.Zero(t, time.Since(start), "flush the burst before the delay expires")
	})
}
