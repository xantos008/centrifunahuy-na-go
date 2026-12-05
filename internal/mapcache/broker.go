// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package mapcache mirrors map broker state on one node. Authoritative reads
// and mutations always go to the underlying broker.
package mapcache

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog/log"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const cachedCursor = "mc1:"
const primaryCursor = "mb1:"

type Broker struct {
	centrifuge.MapBroker
	cfg     configtypes.MapBrokerCache
	options func(string) centrifuge.MapChannelOptions
	budget  budget
	ctx     context.Context
	cancel  context.CancelFunc
	workers chan struct{}
	wg      sync.WaitGroup

	// Membership operations may call the backend. A notification never needs
	// this lock, including while Subscribe waits for its acknowledgement.
	mu      sync.Mutex
	entries map[string]*entry
	events  sync.Map        // channel -> *entry for the pub/sub callback
	local   map[string]bool // node's ordinary map subscriptions
	closed  bool
}

type entry struct {
	name      string
	last      time.Time
	users     int // readers, reconciliation or full-state pins, guarded by Broker.mu
	cost      int64
	keep      int
	streamed  bool
	streamTTL time.Duration
	gate      chan struct{} // serializes primary reads; waiters can cancel

	mu                                    sync.Mutex
	revision                              uint64
	image                                 state
	valid, refreshing, overflow, detached bool
	pending                               []update
}

type update struct {
	pub *centrifuge.Publication
	pos centrifuge.StreamPosition
}

func New(raw centrifuge.MapBroker, cfg configtypes.MapBrokerCache, options func(string) centrifuge.MapChannelOptions) *Broker {
	cfg = cfg.WithDefaults()
	ctx, cancel := context.WithCancel(context.Background())
	return &Broker{MapBroker: raw, cfg: cfg, options: options, budget: budget{limit: defaultBudget}, ctx: ctx, cancel: cancel, workers: make(chan struct{}, cfg.SyncConcurrency), entries: make(map[string]*entry), local: make(map[string]bool)}
}

type eventHandler struct {
	centrifuge.BrokerEventHandler
	b *Broker
}

func (h eventHandler) HandlePublication(ch string, p *centrifuge.Publication, pos centrifuge.StreamPosition, delta bool, prev *centrifuge.Publication) error {
	if v, ok := h.b.events.Load(ch); ok {
		e := v.(*entry)
		e.mu.Lock()
		switch {
		case e.detached:
		case e.refreshing:
			if !e.overflow {
				if len(e.pending) >= e.keep || !h.b.budget.reserve(pubCost(p)) {
					e.overflow = true
				} else {
					e.pending = append(e.pending, update{clonePub(p), pos})
				}
			}
		case e.valid:
			e.valid = e.apply(&h.b.budget, p, pos) == nil
		}
		e.mu.Unlock()
	}
	return h.BrokerEventHandler.HandlePublication(ch, p, pos, delta, prev)
}

func (b *Broker) RegisterEventHandler(h centrifuge.BrokerEventHandler) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return context.Canceled
	}
	if err := b.MapBroker.RegisterEventHandler(eventHandler{h, b}); err != nil {
		return err
	}
	b.wg.Go(b.maintain)
	return nil
}

func (b *Broker) ReliableDelivery() bool {
	d, ok := b.MapBroker.(interface{ ReliableDelivery() bool })
	return ok && d.ReliableDelivery()
}

func (b *Broker) Subscribe(channels ...string) error   { return b.setLocal(true, channels) }
func (b *Broker) Unsubscribe(channels ...string) error { return b.setLocal(false, channels) }

func (b *Broker) setLocal(on bool, channels []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, ch := range channels {
		if b.local[ch] == on {
			continue
		}
		if b.entries[ch] == nil {
			var err error
			if on {
				err = b.MapBroker.Subscribe(ch)
			} else {
				err = b.MapBroker.Unsubscribe(ch)
			}
			if err != nil {
				return err
			}
		}
		if on {
			b.local[ch] = true
		} else {
			delete(b.local, ch)
		}
	}
	return nil
}

func (b *Broker) acquire(ch string, pin bool) (*entry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, context.Canceled
	}
	if e := b.entries[ch]; e != nil {
		e.users++
		e.last = time.Now()
		return e, nil
	}
	if b.cfg.MaxChannels > 0 && len(b.entries) >= b.cfg.MaxChannels {
		var oldest *entry
		for _, e := range b.entries {
			if e.users == 0 && (oldest == nil || e.last.Before(oldest.last)) {
				oldest = e
			}
		}
		if oldest != nil {
			if err := b.evict(oldest); err != nil {
				return nil, err
			}
		} else if !pin {
			return nil, centrifuge.ErrorLimitExceeded
		}
	}
	cost := int64(768 + len(ch))
	if !b.budget.reserve(cost) {
		return nil, centrifuge.ErrorLimitExceeded
	}
	opts := b.options(ch)
	keep := opts.StreamSize
	if keep <= 0 {
		keep = b.cfg.StreamSize
	}
	e := &entry{name: ch, last: time.Now(), users: 1, cost: cost, keep: keep, streamed: opts.Mode.HasStream(), gate: make(chan struct{}, 1)}
	e.streamTTL = opts.StreamTTL
	if e.streamTTL == 0 {
		e.streamTTL = time.Minute
	}
	if !b.local[ch] {
		if err := b.MapBroker.Subscribe(ch); err != nil {
			b.budget.reserve(-cost)
			return nil, err
		}
	}
	b.entries[ch] = e
	b.events.Store(ch, e)
	return e, nil
}

func (b *Broker) release(e *entry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e.users--
	// Pins can temporarily exceed the ordinary channel limit. Retire a
	// released excess entry even when idle-time eviction is disabled.
	if e.users == 0 && !b.closed && b.cfg.MaxChannels > 0 && len(b.entries) > b.cfg.MaxChannels {
		if err := b.evict(e); err != nil {
			log.Warn().Err(err).Msg("map cache eviction deferred")
		}
	}
}

func (b *Broker) evict(e *entry) error {
	if !b.local[e.name] {
		if err := b.MapBroker.Unsubscribe(e.name); err != nil {
			return err
		}
	}
	b.events.Delete(e.name)
	delete(b.entries, e.name)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.detached = true
	b.budget.reserve(-e.cost - e.image.cost)
	e.image = state{}
	return nil
}

func (b *Broker) AcquireFullState(ctx context.Context, ch string) (func(), error) {
	e, err := b.acquire(ch, true)
	if err != nil {
		return nil, err
	}
	if err = b.refresh(ctx, e, false); err != nil {
		b.release(e)
		return nil, err
	}
	return sync.OnceFunc(func() { b.release(e) }), nil
}

// FullState reads a pinned snapshot. A derived ticker must never bypass the
// cache or serialize a partial image when it reaches the memory budget.
func (b *Broker) FullState(ctx context.Context, ch string, after uint64) ([]*centrifuge.Publication, uint64, error) {
	v, ok := b.events.Load(ch)
	if !ok {
		return nil, 0, centrifuge.ErrorNotAvailable
	}
	e := v.(*entry)
	if after == 0 {
		if err := b.refresh(ctx, e, false); err != nil {
			return nil, 0, err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if after != 0 && e.refreshing {
		return nil, after, nil
	}
	if !e.valid {
		return nil, 0, centrifuge.ErrorUnrecoverablePosition
	}
	if after != 0 && after == e.revision {
		return nil, e.revision, nil
	}
	result, err := e.image.page(centrifuge.MapReadStateOptions{Limit: -1})
	return result.Publications, e.revision, err
}

func (b *Broker) ReadState(ctx context.Context, ch string, o centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error) {
	cursor, ours := strings.CutPrefix(o.Cursor, cachedCursor)
	if !o.AllowCached {
		return b.MapBroker.ReadState(ctx, ch, o)
	}
	if o.Cursor != "" && !ours {
		o.Cursor = strings.TrimPrefix(o.Cursor, primaryCursor)
		return b.primaryPage(ctx, ch, o)
	}
	e, err := b.acquire(ch, false)
	if err == nil {
		defer b.release(e)
		err = b.refresh(ctx, e, false)
		if err == nil {
			e.mu.Lock()
			defer e.mu.Unlock()
			if !e.valid {
				return centrifuge.MapStateResult{}, centrifuge.ErrorUnrecoverablePosition
			}
			o.Cursor = cursor
			return e.image.page(o)
		}
	}
	if errors.Is(err, centrifuge.ErrorLimitExceeded) && !ours {
		return b.primaryPage(ctx, ch, o)
	}
	return centrifuge.MapStateResult{}, err
}

func (b *Broker) primaryPage(ctx context.Context, ch string, o centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error) {
	o.AllowCached = false
	page, err := b.MapBroker.ReadState(ctx, ch, o)
	if page.Cursor != "" {
		page.Cursor = primaryCursor + page.Cursor
	}
	return page, err
}

func (b *Broker) ReadStream(ctx context.Context, ch string, o centrifuge.MapReadStreamOptions) (centrifuge.MapStreamResult, error) {
	if !o.AllowCached {
		return b.MapBroker.ReadStream(ctx, ch, o)
	}
	e, err := b.acquire(ch, false)
	if err == nil {
		defer b.release(e)
		err = b.refresh(ctx, e, false)
		if err == nil {
			e.mu.Lock()
			if e.valid {
				result, ok := e.image.stream(o.Filter, time.Now().Add(-e.streamTTL).UnixMilli())
				if ok {
					e.mu.Unlock()
					return result, nil
				}
			}
			e.mu.Unlock()
		}
	}
	if err != nil && !errors.Is(err, centrifuge.ErrorLimitExceeded) {
		return centrifuge.MapStreamResult{}, err
	}
	o.AllowCached = false
	return b.MapBroker.ReadStream(ctx, ch, o)
}

func (b *Broker) Clear(ctx context.Context, ch string, opts centrifuge.MapClearOptions) error {
	if err := b.MapBroker.Clear(ctx, ch, opts); err != nil {
		return err
	}
	if v, ok := b.events.Load(ch); ok {
		e := v.(*entry)
		e.mu.Lock()
		e.valid = false
		e.overflow = e.refreshing
		e.mu.Unlock()
	}
	return nil
}

func (b *Broker) Close(ctx context.Context) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.cancel()
	b.mu.Unlock()
	b.wg.Wait()
	b.mu.Lock()
	for ch, e := range b.entries {
		b.events.Delete(ch)
		e.mu.Lock()
		e.detached = true
		e.valid = false
		b.budget.reserve(-e.image.cost - e.cost)
		e.image = state{}
		e.mu.Unlock()
	}
	clear(b.entries)
	clear(b.local)
	b.mu.Unlock()
	if c, ok := b.MapBroker.(centrifuge.Closer); ok {
		return c.Close(ctx)
	}
	return nil
}
