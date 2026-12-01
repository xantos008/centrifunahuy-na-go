// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"

	"github.com/centrifugal/centrifuge"
)

const maxCacheEmptyFlights = 128

type cacheEmptyKey struct {
	channel   string
	proxyName string
}

type cacheEmptyFlight struct {
	done  chan struct{}
	reply centrifuge.CacheEmptyReply
	err   error
}

type cacheEmptyFlights struct {
	mu     sync.Mutex
	active map[cacheEmptyKey]*cacheEmptyFlight
}

// SetupCacheEmpty attaches the cache recovery hook to the node before it starts.
func (h *Handler) SetupCacheEmpty(serviceCtx context.Context) {
	if len(h.proxyMap.CacheEmptyProxies) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(serviceCtx)
	go func() {
		defer cancel()
		select {
		case <-h.node.NotifyShutdown():
		case <-ctx.Done():
		}
	}()
	flights := cacheEmptyFlights{active: make(map[cacheEmptyKey]*cacheEmptyFlight)}
	h.node.OnCacheEmpty(func(event centrifuge.CacheEmptyEvent) (centrifuge.CacheEmptyReply, error) {
		opts, found, err := h.cfgContainer.ChannelOptionsRef(event.Channel)
		if err != nil || !found || !opts.CacheEmptyProxyEnabled {
			return centrifuge.CacheEmptyReply{}, nil
		}
		name := config.CacheEmptyProxyName(opts.CacheEmptyProxyName)
		p, ok := h.proxyMap.CacheEmptyProxies[name]
		if !ok {
			return centrifuge.CacheEmptyReply{}, errors.New("cache empty proxy is unavailable")
		}
		return flights.do(ctx, cacheEmptyKey{channel: event.Channel, proxyName: name}, func() (centrifuge.CacheEmptyReply, error) {
			// The recovery hook also runs when filters hide every publication.
			// Check unfiltered history before asking the backend to repopulate it.
			history, err := h.node.History(event.Channel, centrifuge.WithLimit(1), centrifuge.WithReverse(true), centrifuge.WithHistoryMetaTTL(opts.HistoryMetaTTL.ToDuration()))
			if err != nil {
				return centrifuge.CacheEmptyReply{}, errors.New("cache empty history check failed")
			}
			if len(history.Publications) > 0 {
				// A concurrent writer may have populated the cache since the
				// original miss. Retry once with this subscriber's filters.
				return centrifuge.CacheEmptyReply{Populated: true}, nil
			}
			started := time.Now()
			resp, err := p.ProxyCacheEmpty(ctx, &proxyproto.NotifyCacheEmptyRequest{Channel: event.Channel})
			labels := []string{p.Protocol(), "cache_empty", name}
			duration := time.Since(started).Seconds()
			metrics.ProxyCallDurationSummary.WithLabelValues(labels...).Observe(duration)
			metrics.ProxyCallDurationHistogram.WithLabelValues(labels...).Observe(duration)
			if err != nil || resp.GetResult() == nil {
				metrics.ProxyCallErrorCount.WithLabelValues(labels...).Inc()
				return centrifuge.CacheEmptyReply{}, errors.New("cache empty proxy request failed")
			}
			return centrifuge.CacheEmptyReply{Populated: resp.GetResult().GetPopulated()}, nil
		})
	})
}

func (f *cacheEmptyFlights) do(ctx context.Context, key cacheEmptyKey, run func() (centrifuge.CacheEmptyReply, error)) (centrifuge.CacheEmptyReply, error) {
	f.mu.Lock()
	if active, ok := f.active[key]; ok {
		f.mu.Unlock()
		select {
		case <-active.done:
			return active.reply, active.err
		case <-ctx.Done():
			return centrifuge.CacheEmptyReply{}, ctx.Err()
		}
	}
	if len(f.active) >= maxCacheEmptyFlights {
		f.mu.Unlock()
		return centrifuge.CacheEmptyReply{}, errors.New("cache empty proxy concurrency limit reached")
	}
	active := &cacheEmptyFlight{done: make(chan struct{})}
	f.active[key] = active
	f.mu.Unlock()

	if active.err = ctx.Err(); active.err == nil {
		active.reply, active.err = run()
	}
	f.mu.Lock()
	delete(f.active, key)
	close(active.done)
	f.mu.Unlock()
	return active.reply, active.err
}
