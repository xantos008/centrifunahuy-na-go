// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func testHistoryFlightKey(t *testing.T) {
	cursor := &StreamPosition{Offset: 3, Epoch: "a"}
	queries := []struct {
		channel string
		opts    HistoryOptions
	}{
		{"room,offset:3,epoch:a", HistoryOptions{}},
		{"room", HistoryOptions{Filter: HistoryFilter{Since: cursor}}},
		{"room", HistoryOptions{}},
		{"room", HistoryOptions{Filter: HistoryFilter{Since: &StreamPosition{}}}},
		{"room", HistoryOptions{Filter: HistoryFilter{Limit: 2}}},
		{"room", HistoryOptions{Filter: HistoryFilter{Reverse: true}}},
		{"room", HistoryOptions{MetaTTL: time.Second}},
	}
	seen := make(map[string]bool)
	for _, query := range queries {
		key := historyFlightKey(query.channel, query.opts)
		require.False(t, seen[key])
		seen[key] = true
	}
}

func testHistoryIsolationAndRetry(t *testing.T) {
	left, err := New(Config{UseReadSingleFlight: true})
	require.NoError(t, err)
	right, err := New(Config{UseReadSingleFlight: true})
	require.NoError(t, err)

	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		unblock := make(chan struct{})
		unavailable := errors.New("backend unavailable")
		left.SetBroker(&TestBroker{historyFunc: func(string, HistoryOptions) ([]*Publication, StreamPosition, error) {
			if calls.Add(1) == 1 {
				<-unblock
				return nil, StreamPosition{}, unavailable
			}
			return nil, StreamPosition{Epoch: "left"}, nil
		}})
		right.SetBroker(&TestBroker{historyFunc: func(string, HistoryOptions) ([]*Publication, StreamPosition, error) {
			return nil, StreamPosition{Epoch: "right"}, nil
		}})

		errs := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := left.History("room")
				errs <- err
			}()
		}
		synctest.Wait()
		require.EqualValues(t, 1, calls.Load())
		result, err := right.History("room")
		require.NoError(t, err)
		require.Equal(t, "right", result.Epoch)
		close(unblock)
		for range 2 {
			require.ErrorIs(t, <-errs, unavailable)
		}
		result, err = left.History("room")
		require.NoError(t, err)
		require.Equal(t, "left", result.Epoch)
		require.EqualValues(t, 2, calls.Load())
	})
}

// Each map caller must retain its own deadline when the server enables read coalescing.
type contextMapStatsBroker struct {
	MapBroker
	release chan struct{}
}

func (b *contextMapStatsBroker) Stats(ctx context.Context, _ string) (MapStats, error) {
	select {
	case <-ctx.Done():
		return MapStats{}, ctx.Err()
	case <-b.release:
		return MapStats{}, nil
	}
}

func testIndependentMapCancellation(t *testing.T) {
	n, err := New(Config{UseReadSingleFlight: true})
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		broker := &contextMapStatsBroker{release: make(chan struct{})}
		n.SetMapBroker(broker)
		canceled, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := make(chan error, 1)
		second := make(chan error, 1)
		go func() { _, err := n.MapStats(canceled, "room"); first <- err }()
		synctest.Wait()
		go func() { _, err := n.MapStats(t.Context(), "room"); second <- err }()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-first, context.Canceled)
		close(broker.release)
		require.NoError(t, <-second)
	})
}

type gatedPresence struct {
	TestPresenceManager
	release      chan struct{}
	reads, stats atomic.Int32
}

func (m *gatedPresence) Presence(string) (map[string]*ClientInfo, error) {
	m.reads.Add(1)
	<-m.release
	return map[string]*ClientInfo{"client": {UserID: "user"}}, nil
}

func (m *gatedPresence) PresenceStats(string) (PresenceStats, error) {
	m.stats.Add(1)
	<-m.release
	return PresenceStats{NumClients: 1, NumUsers: 1}, nil
}

func testReadSingleFlightPresence(t *testing.T) {
	n, err := New(Config{UseReadSingleFlight: true})
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		manager := &gatedPresence{release: make(chan struct{})}
		n.SetPresenceManager(manager)
		users := make(chan string, 2)
		counts := make(chan int, 2)
		for range 2 {
			go func() {
				result, err := n.Presence("room")
				if err != nil {
					t.Error(err)
					return
				}
				users <- result.Presence["client"].UserID
			}()
			go func() {
				result, err := n.PresenceStats("room")
				if err != nil {
					t.Error(err)
					return
				}
				counts <- result.NumUsers
			}()
		}
		synctest.Wait()
		close(manager.release)
		synctest.Wait()
		require.EqualValues(t, 1, manager.reads.Load())
		require.EqualValues(t, 1, manager.stats.Load())
		require.Len(t, users, 2)
		require.Len(t, counts, 2)
		for range 2 {
			require.Equal(t, "user", <-users)
			require.Equal(t, 1, <-counts)
		}
	})
}
