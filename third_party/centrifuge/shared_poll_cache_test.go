// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
)

func testCedrazekaSharedPollDataBudget(t *testing.T) {
	const cached, deferred, key = "test:cached", "test:deferred", "item"
	const value, larger = `{"v":1}`, `{"v":222}`
	node := newTestNodeWithSharedPoll(t, SharedPollChannelOptions{
		Mode: SharedPollModeVersioned, KeepLatestData: true, RefreshInterval: time.Hour,
	})
	m := node.sharedPollManager
	m.dataBudget.limit = int64(len(value))
	node.OnSharedPoll(func(_ context.Context, e SharedPollEvent) (SharedPollResult, error) {
		result := SharedPollResult{}
		for _, item := range e.Items {
			if item.Version == 0 {
				result.Items = append(result.Items, SharedPollRefreshItem{Key: item.Key, Version: 1, Data: []byte(value)})
			}
		}
		return result, nil
	})
	setupSharedPollHandlers(node)
	open := func(channel string) *Client {
		t.Helper()
		c := newTestClientV2(t, node, "user")
		connectClientV2(t, c)
		subscribeSharedPollClient(t, c, channel)
		return c
	}
	track := func(c *Client, channel string) []*protocol.Publication {
		t.Helper()
		return trackSharedPollClientWithReply(t, c, channel, []*protocol.KeyedItem{{Key: key}}).GetItems()
	}
	awaitVersion := func(c *Client, channel string, version uint64) {
		t.Helper()
		require.Eventually(t, func() bool {
			c.mu.RLock()
			defer c.mu.RUnlock()
			entry := c.keyed.trackedKeys[channel][key]
			return entry != nil && entry.version == version
		}, time.Second, time.Millisecond)
	}
	first := open(cached)
	require.Empty(t, track(first, cached))
	awaitVersion(first, cached, 1)
	require.EqualValues(t, len(value), m.dataBudget.used.Load())

	second := open(deferred)
	require.Empty(t, track(second, deferred))
	awaitVersion(second, deferred, 1)
	require.Empty(t, m.getCachedData(deferred, []TrackItem{{Key: key}}))
	require.EqualValues(t, len(value), m.dataBudget.used.Load())
	warm := open(deferred)
	require.Empty(t, track(warm, deferred))
	awaitVersion(warm, deferred, 1)

	// Replacing the first cached value with one that does not fit frees its
	// previous allocation. A warm track can then repopulate the second room.
	require.NoError(t, node.SharedPollPublish(t.Context(), cached, key, 2, "", []byte(larger)))
	require.Zero(t, m.dataBudget.used.Load())
	require.Empty(t, m.getCachedData(cached, []TrackItem{{Key: key}}))
	repopulate := open(deferred)
	require.Empty(t, track(repopulate, deferred))
	awaitVersion(repopulate, deferred, 1)
	require.EqualValues(t, len(value), m.dataBudget.used.Load())
	require.Len(t, m.getCachedData(deferred, []TrackItem{{Key: key}}), 1)

	// Tracked entries can stay allocated briefly across a publisher epoch
	// change, but their old payloads must stop consuming the budget.
	m.mu.RLock()
	s := m.channels[deferred]
	m.mu.RUnlock()
	s.flipEpochAndCollectClients(nil, "new")
	require.Zero(t, m.dataBudget.used.Load())
	require.Empty(t, m.getCachedData(deferred, []TrackItem{{Key: key}}))
	require.NoError(t, node.SharedPollPublish(t.Context(), deferred, key, 1, "new", []byte(value)))
	require.EqualValues(t, len(value), m.dataBudget.used.Load())
	m.SharedPollRevokeKeys(deferred, []string{key}, nil, nil)
	require.Zero(t, m.dataBudget.used.Load())
}

func testCedrazekaSharedPollTrackJoinCatchup(t *testing.T) {
	const channel, key = "test:join", "item"
	const original, updated = `{"v":1}`, `{"v":222}`
	for _, tc := range []struct {
		name  string
		size  int
		polls int32
	}{
		{name: "retained", size: len(updated), polls: 1},
		{name: "deferred", size: len(original), polls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := newTestNodeWithSharedPoll(t, SharedPollChannelOptions{
				KeepLatestData: true, Mode: SharedPollModeVersioned, RefreshInterval: time.Hour,
			})
			node.sharedPollManager.dataBudget.limit = int64(tc.size)
			var version atomic.Uint64
			version.Store(1)
			var polls atomic.Int32
			node.OnSharedPoll(func(_ context.Context, event SharedPollEvent) (SharedPollResult, error) {
				polls.Add(1)
				if len(event.Items) != 1 || event.Items[0].Version != 0 {
					return SharedPollResult{}, nil
				}
				v := version.Load()
				data := original
				if v == 2 {
					data = updated
				}
				return SharedPollResult{Items: []SharedPollRefreshItem{{Key: key, Version: v, Data: []byte(data)}}}, nil
			})
			setupSharedPollHandlers(node)
			open := func() *Client {
				t.Helper()
				client := newTestClientV2(t, node, "user")
				connectClientV2(t, client)
				subscribeSharedPollClient(t, client, channel)
				return client
			}
			awaitVersion := func(c *Client, v uint64) {
				t.Helper()
				require.Eventually(t, func() bool {
					c.mu.RLock()
					defer c.mu.RUnlock()
					item := c.keyed.trackedKeys[channel][key]
					return item != nil && item.version == v
				}, time.Second, time.Millisecond)
			}
			first := open()
			trackSharedPollClient(t, first, channel, []*protocol.KeyedItem{{Key: key}})
			awaitVersion(first, 1)

			joining := open()
			req := &protocol.SubRefreshRequest{
				Channel: channel, Type: typeTrack,
				Track: []*protocol.TrackBatch{{Items: []*protocol.KeyedItem{{Key: key, Version: 1}}}},
			}
			rw := &replyWriter{write: func(reply *protocol.Reply) {
				require.NotNil(t, reply.SubRefresh)
				require.Empty(t, reply.SubRefresh.Items)
				// The track reply has been enqueued, but the client is not yet
				// in the hub. An ordinary poll would skip the new version.
				version.Store(2)
				require.NoError(t, node.SharedPollPublish(t.Context(), channel, key, 2, "", []byte(updated)))
			}}
			require.NoError(t, joining.handleSubRefresh(req, &protocol.Command{Id: 2, SubRefresh: req}, time.Now(), rw))
			awaitVersion(joining, 2)
			require.Equal(t, tc.polls, polls.Load())
		})
	}
}

func testCedrazekaSharedPollVersionlessDataBudget(t *testing.T) {
	node := newTestNodeWithSharedPoll(t)
	budget := sharedPollDataBudget{limit: 5}
	s := &sharedPollChannelState{
		opts:       SharedPollChannelOptions{KeepLatestData: true},
		itemIndex:  map[string]*sharedPollTrackedEntry{"item": {}},
		dataBudget: &budget,
	}
	entry := s.itemIndex["item"]
	hub := newKeyedHub()
	deliver := func(data string) {
		s.onRefreshResponse("test:channel", "", []SharedPollRefreshItem{{Key: "item", Data: []byte(data)}}, hub, node)
	}
	deliver("old")
	require.Equal(t, []byte("old"), entry.data)
	deliver("new and bigger")
	require.Nil(t, entry.data)
	require.EqualValues(t, 2, entry.version)
	require.Zero(t, budget.used.Load())
	deliver("new and bigger")
	require.EqualValues(t, 2, entry.version, "an unchanged payload outside the cache should retain its synthetic version")
	deliver("new")
	require.EqualValues(t, 3, entry.version)
	require.Equal(t, []byte("new"), entry.data)
	s.onRefreshResponse("test:channel", "", []SharedPollRefreshItem{{Key: "item", Removed: true}}, hub, node)
	require.Zero(t, budget.used.Load())
}
