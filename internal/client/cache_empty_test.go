// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
)

type cacheEmptyWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (c cacheEmptyWaitContext) Done() <-chan struct{} {
	select {
	case c.waiting <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestCacheEmptyFlightsCoalesce(t *testing.T) {
	type result struct {
		reply centrifuge.CacheEmptyReply
		err   error
	}
	flights := cacheEmptyFlights{active: make(map[cacheEmptyKey]*cacheEmptyFlight)}
	key := cacheEmptyKey{channel: "cache:item", proxyName: "default"}
	started := make(chan struct{})
	release := make(chan struct{})
	first := make(chan result, 1)
	go func() {
		reply, err := flights.do(t.Context(), key, func() (centrifuge.CacheEmptyReply, error) {
			close(started)
			select {
			case <-release:
				return centrifuge.CacheEmptyReply{Populated: true}, nil
			case <-t.Context().Done():
				return centrifuge.CacheEmptyReply{}, t.Context().Err()
			}
		})
		first <- result{reply: reply, err: err}
	}()
	<-started
	waiting := make(chan struct{}, 1)
	second := make(chan result, 1)
	go func() {
		ctx := cacheEmptyWaitContext{Context: t.Context(), waiting: waiting}
		reply, err := flights.do(ctx, key, func() (centrifuge.CacheEmptyReply, error) {
			return centrifuge.CacheEmptyReply{}, fmt.Errorf("concurrent cache miss launched another request")
		})
		second <- result{reply: reply, err: err}
	}()
	select {
	case <-waiting:
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent cache miss did not wait for the active request")
	}
	close(release)
	for _, out := range []result{<-first, <-second} {
		require.NoError(t, out.err)
		require.True(t, out.reply.Populated)
	}
	require.Empty(t, flights.active)
}

func TestCacheEmptyFlightsBound(t *testing.T) {
	flights := cacheEmptyFlights{active: make(map[cacheEmptyKey]*cacheEmptyFlight)}
	for i := range maxCacheEmptyFlights {
		key := cacheEmptyKey{channel: fmt.Sprint(i), proxyName: "default"}
		flights.active[key] = &cacheEmptyFlight{done: make(chan struct{})}
	}
	_, err := flights.do(t.Context(), cacheEmptyKey{channel: "another", proxyName: "default"}, func() (centrifuge.CacheEmptyReply, error) {
		t.Fatal("request beyond the concurrency limit started")
		return centrifuge.CacheEmptyReply{}, nil
	})
	require.ErrorContains(t, err, "concurrency limit reached")
}
