//go:build integration

// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
)

func TestRedisTopologyMapFullStateLocalTicks(t *testing.T) {
	redisTopologyEnabled(t)
	redis := redisTopologyPorts(t, 1)[0]
	redis.start(t, false)
	cfg := strings.Replace(fmt.Sprintf(mapFullStateConfig, "1h"),
		`"type":"memory","cache":{"enabled":true}`,
		fmt.Sprintf(`"type":"redis","redis":{"address":%q,"prefix":"full-state-two-node"},"cache":{"enabled":true}`, redis.addr()), 1)
	nodeA := startMapCacheApp(t, cfg)
	nodeB := startMapCacheApp(t, cfg)
	const source, derived = "maps:room", "frames:maps:room"
	const key = "a"
	value := func(step int) []byte {
		return fmt.Appendf(nil, `{"state":%q,"step":%d}`, strings.Repeat("data", 128), step)
	}
	frame := func(step int) []byte {
		return fmt.Appendf(nil, `[["a",%s]]`, value(step))
	}
	publish := func(node *App, step int) {
		t.Helper()
		_, err := node.node.MapPublish(t.Context(), source, key, centrifuge.MapPublishOptions{Data: value(step)})
		require.NoError(t, err)
	}
	tick := func(node *App, step int) {
		t.Helper()
		// Read the already-pinned cache; the normal API can read the primary.
		require.Eventually(t, func() bool {
			entries, _, err := node.fullStateCache(source).FullState(t.Context(), source, 0)
			return err == nil && len(entries) == 1 && string(entries[0].Data) == string(value(step))
		}, 2*time.Second, time.Millisecond)
		group := node.mapFullState.groups[0]
		group.tick(t.Context(), group.channel(derived, source), time.Now(), true)
	}

	publish(nodeB, 1)
	first := connectBandwidthDelta(t, nodeA, "json")
	requireMapFullStateSnapshot(t, first, 2, derived, "fossil", frame(1))

	publish(nodeA, 2)
	second := connectBandwidthDelta(t, nodeB, "json")
	requireMapFullStateSnapshot(t, second, 2, derived, "fossil", frame(2))

	// Each side has its own previous frame. Ticking A must not send a frame
	// to B, whose first live patch has a different base.
	publish(nodeB, 3)
	tick(nodeA, 3)
	requireBandwidthDeltaPublication(t, first, derived, "", frame(1), frame(3), true, true)
	publish(nodeA, 4)
	tick(nodeB, 4)
	requireBandwidthDeltaPublication(t, second, derived, "", frame(2), frame(4), true, true)
	publish(nodeB, 5)
	tick(nodeA, 5)
	requireBandwidthDeltaPublication(t, first, derived, "", frame(3), frame(5), true, true)
}
