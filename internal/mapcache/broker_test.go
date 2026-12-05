// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package mapcache

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type testBroker struct {
	centrifuge.MapBroker
	observer   centrifuge.BrokerEventHandler
	state      func(context.Context, string, centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error)
	stream     func(context.Context, string, centrifuge.MapReadStreamOptions) (centrifuge.MapStreamResult, error)
	sub, unsub atomic.Int32
}

func (r *testBroker) RegisterEventHandler(h centrifuge.BrokerEventHandler) error {
	r.observer = h
	return nil
}
func (r *testBroker) Subscribe(ch ...string) error   { r.sub.Add(int32(len(ch))); return nil }
func (r *testBroker) Unsubscribe(ch ...string) error { r.unsub.Add(int32(len(ch))); return nil }
func (r *testBroker) ReadState(ctx context.Context, ch string, o centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error) {
	return r.state(ctx, ch, o)
}
func (r *testBroker) ReadStream(ctx context.Context, ch string, o centrifuge.MapReadStreamOptions) (centrifuge.MapStreamResult, error) {
	return r.stream(ctx, ch, o)
}

type sink struct{ centrifuge.BrokerEventHandler }

func (sink) HandlePublication(string, *centrifuge.Publication, centrifuge.StreamPosition, bool, *centrifuge.Publication) error {
	return nil
}

func newTestCache(t *testing.T, raw *testBroker, cfg configtypes.MapBrokerCache, mode centrifuge.MapMode) *Broker {
	t.Helper()
	b := New(raw, cfg, func(string) centrifuge.MapChannelOptions { return centrifuge.MapChannelOptions{Mode: mode} })
	require.NoError(t, b.RegisterEventHandler(sink{}))
	t.Cleanup(func() { require.NoError(t, b.Close(context.Background())); require.Zero(t, b.budget.used.Load()) })
	return b
}

func TestChannelLoadAndSyncConcurrency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls, active, peak atomic.Int32
		block := make(chan struct{}, 10)
		blocked := atomic.Bool{}
		blocked.Store(true)
		raw := &testBroker{state: func(ctx context.Context, _ string, o centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error) {
			if o.AllowCached {
				return centrifuge.MapStateResult{}, fmt.Errorf("non-primary cache load")
			}
			calls.Add(1)
			n := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
			}
			if blocked.Load() {
				select {
				case <-block:
				case <-ctx.Done():
					return centrifuge.MapStateResult{}, ctx.Err()
				}
			}
			return centrifuge.MapStateResult{}, nil
		}}
		cfg := configtypes.MapBrokerCache{SyncConcurrency: 2, SyncInterval: configtypes.Duration(time.Second)}
		b := newTestCache(t, raw, cfg, centrifuge.MapModeEphemeral)
		var wg sync.WaitGroup
		errs := make(chan error, 10)
		for _, ch := range []string{"a", "a", "a", "b", "c", "d"} {
			wg.Go(func() {
				_, err := b.ReadState(t.Context(), ch, centrifuge.MapReadStateOptions{Limit: -1, AllowCached: true})
				errs <- err
			})
		}
		synctest.Wait()
		require.EqualValues(t, 2, active.Load())
		blocked.Store(false)
		block <- struct{}{}
		block <- struct{}{}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
		require.EqualValues(t, 4, calls.Load())
		blocked.Store(true)
		time.Sleep(time.Second)
		synctest.Wait()
		require.EqualValues(t, 2, active.Load(), "sync workers")
		blocked.Store(false)
		block <- struct{}{}
		block <- struct{}{}
		synctest.Wait()
		require.EqualValues(t, 8, calls.Load())
		require.EqualValues(t, 2, peak.Load())
	})
}

func TestCachePinsIdleAndBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw := &testBroker{state: func(context.Context, string, centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error) {
			return centrifuge.MapStateResult{}, nil
		}}
		b := newTestCache(t, raw, configtypes.MapBrokerCache{MaxChannels: 1, IdleTimeout: configtypes.Duration(time.Second)}, centrifuge.MapModeEphemeral)
		require.NoError(t, b.Subscribe("one"))
		pin1, err := b.AcquireFullState(t.Context(), "one")
		require.NoError(t, err)
		pin2, err := b.AcquireFullState(t.Context(), "two")
		require.NoError(t, err)
		require.EqualValues(t, 2, raw.sub.Load())
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.EqualValues(t, 0, raw.unsub.Load())
		pin2()
		require.Len(t, b.entries, 1, "release restores the configured count before idle eviction")
		pin1()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.EqualValues(t, 1, raw.unsub.Load(), "the ordinary subscription still owns one")
		require.NoError(t, b.Unsubscribe("one"))
		require.EqualValues(t, 2, raw.unsub.Load())
		require.Zero(t, b.budget.used.Load())
		b.budget.limit = 800
		release, err := b.AcquireFullState(t.Context(), "x")
		require.NoError(t, err)
		_, err = b.AcquireFullState(t.Context(), "y")
		require.ErrorIs(t, err, centrifuge.ErrorLimitExceeded)
		release()
	})
}

func TestPagedLoadReplaysConcurrentRemoveAndUpdate(t *testing.T) {
	pos := func(n uint64) centrifuge.StreamPosition { return centrifuge.StreamPosition{Epoch: "one", Offset: n} }
	pub := func(key, val string, n uint64) *centrifuge.Publication {
		return &centrifuge.Publication{Key: key, Data: []byte(val), Offset: n, Removed: val == ""}
	}
	history := []*centrifuge.Publication{pub("a", "old", 1), pub("b", "old", 2), pub("a", "", 3), pub("b", "new", 4), pub("c", "last", 5)}
	raw := &testBroker{}
	raw.state = func(_ context.Context, ch string, o centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error) {
		require.False(t, o.AllowCached)
		if o.Cursor == "" {
			return centrifuge.MapStateResult{Publications: history[:1], Position: pos(2), Cursor: "p"}, nil
		}
		require.Equal(t, pos(2), *o.Revision)
		for _, p := range history[2:] {
			require.NoError(t, raw.observer.HandlePublication(ch, p, pos(p.Offset), false, nil))
		}
		return centrifuge.MapStateResult{Publications: history[3:], Position: pos(5)}, nil
	}
	raw.stream = func(_ context.Context, _ string, o centrifuge.MapReadStreamOptions) (centrifuge.MapStreamResult, error) {
		require.False(t, o.AllowCached)
		start := int(o.Filter.Since.Offset)
		end := min(len(history), start+o.Filter.Limit)
		return centrifuge.MapStreamResult{Publications: history[start:end], Position: pos(5)}, nil
	}
	b := newTestCache(t, raw, configtypes.MapBrokerCache{SyncBatchSize: 1, StreamSize: 4}, centrifuge.MapModePersistent)
	res, err := b.ReadState(t.Context(), "ch", centrifuge.MapReadStateOptions{Limit: -1, AllowCached: true})
	require.NoError(t, err)
	require.Equal(t, pos(5), res.Position)
	require.Equal(t, history[3:], res.Publications)
	clear(res.Publications[0].Data)
	tail, err := b.ReadStream(t.Context(), "ch", centrifuge.MapReadStreamOptions{Filter: centrifuge.StreamFilter{Limit: -1, Since: new(pos(1))}, AllowCached: true})
	require.NoError(t, err)
	require.Equal(t, history[1:], tail.Publications)
	r, err := b.ReadState(t.Context(), "ch", centrifuge.MapReadStateOptions{Limit: 1, AllowCached: true})
	require.NoError(t, err)
	require.Equal(t, "b", r.Publications[0].Key)
	r, err = b.ReadState(t.Context(), "ch", centrifuge.MapReadStateOptions{Limit: 1, AllowCached: true, Cursor: r.Cursor, Revision: &res.Position})
	require.NoError(t, err)
	require.Equal(t, "c", r.Publications[0].Key)
}

func TestCachePressurePreservesPrimaryCursor(t *testing.T) {
	// A native cursor is opaque; it can itself start with the cache marker.
	const native = "mc1:last"
	raw := &testBroker{state: func(_ context.Context, _ string, o centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error) {
		require.False(t, o.AllowCached)
		if o.Cursor == "" {
			return centrifuge.MapStateResult{Cursor: native}, nil
		}
		require.Equal(t, native, o.Cursor)
		return centrifuge.MapStateResult{Publications: []*centrifuge.Publication{{Key: "last"}}}, nil
	}}
	b := newTestCache(t, raw, configtypes.MapBrokerCache{}, centrifuge.MapModeEphemeral)
	b.budget.limit = 1
	o := centrifuge.MapReadStateOptions{Limit: 1, AllowCached: true}
	first, err := b.ReadState(t.Context(), "ch", o)
	require.NoError(t, err)
	require.NotEmpty(t, first.Cursor)
	o.Cursor = first.Cursor
	last, err := b.ReadState(t.Context(), "ch", o)
	require.NoError(t, err)
	require.Len(t, last.Publications, 1)
	require.Empty(t, last.Cursor)
	_, err = b.AcquireFullState(t.Context(), "ch")
	require.ErrorIs(t, err, centrifuge.ErrorLimitExceeded)
}

func TestCacheShutdownCancelsColdLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		raw := &testBroker{state: func(ctx context.Context, _ string, _ centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error) {
			close(started)
			<-ctx.Done()
			return centrifuge.MapStateResult{}, ctx.Err()
		}}
		b := newTestCache(t, raw, configtypes.MapBrokerCache{}, centrifuge.MapModeEphemeral)
		done := make(chan error, 1)
		go func() {
			_, err := b.ReadState(t.Context(), "loading", centrifuge.MapReadStateOptions{Limit: 1, AllowCached: true})
			done <- err
		}()
		<-started
		require.NoError(t, b.Close(t.Context()))
		require.ErrorIs(t, <-done, context.Canceled)
		require.Zero(t, b.budget.used.Load())
	})
}

func TestRetainedStreamWindow(t *testing.T) {
	b := budget{limit: defaultBudget}
	s := state{entries: make(map[string]*centrifuge.Publication), position: centrifuge.StreamPosition{Epoch: "a", Offset: 4}}
	for offset := uint64(1); offset <= 4; offset++ {
		require.NoError(t, s.put(&b, &centrifuge.Publication{Offset: offset, Key: "key", Time: int64(offset)}, 2))
	}
	require.Len(t, s.history, 2)
	filter := centrifuge.StreamFilter{Since: &centrifuge.StreamPosition{Epoch: "a", Offset: 2}, Limit: -1}
	tail, ok := s.stream(filter, 3)
	require.True(t, ok)
	require.EqualValues(t, 3, tail.Publications[0].Offset)
	require.EqualValues(t, 4, tail.Publications[1].Offset)
	_, ok = s.stream(filter, 4)
	require.False(t, ok, "expired first publication requires an authoritative read")
	filter.Since.Offset = 1
	_, ok = s.stream(filter, 0)
	require.False(t, ok, "a trimmed prefix requires an authoritative read")
}
