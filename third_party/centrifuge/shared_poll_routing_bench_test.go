// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"context"
	"strconv"
	"testing"
	"time"
)

// Compare a complete safety poll with a targeted invalidation of one key in
// the same versioned channel. The backend reports that all versions are current.
func BenchmarkSharedPollKeyRouting(b *testing.B) {
	for _, path := range []string{"timer", "notification"} {
		b.Run(path, func(b *testing.B) {
			node, err := New(Config{})
			if err != nil {
				b.Fatal(err)
			}
			const channel = "poll:bench"
			node.keyedManager.getOrCreateChannel(channel, keyedChannelOptions{})
			var calls, items int
			node.OnSharedPoll(func(_ context.Context, event SharedPollEvent) (SharedPollResult, error) {
				calls++
				items += len(event.Items)
				return SharedPollResult{}, nil
			})
			state := &sharedPollChannelState{
				opts:      SharedPollChannelOptions{Mode: SharedPollModeVersioned, RefreshInterval: time.Second},
				itemIndex: make(map[string]*sharedPollTrackedEntry),
			}
			for i := range 1000 {
				state.itemIndex[strconv.Itoa(i)] = &sharedPollTrackedEntry{version: 1}
			}
			sem := make(chan struct{}, 1)
			b.ReportAllocs()
			for b.Loop() {
				if path == "timer" {
					state.runRefreshCycle(context.Background(), node, channel, sem, time.Second)
				} else {
					state.runNotifiedRefreshCycle(context.Background(), node, channel, []string{"17"}, sem)
				}
			}
			b.ReportMetric(float64(calls)/float64(b.N), "calls/op")
			b.ReportMetric(float64(items)/float64(b.N), "keys/op")
		})
	}
}
