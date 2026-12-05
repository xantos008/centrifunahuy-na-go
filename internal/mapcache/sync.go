// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package mapcache

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog/log"
)

func (e *entry) apply(b *budget, p *centrifuge.Publication, pos centrifuge.StreamPosition) error {
	keep := 0
	if e.streamed {
		if pos.Epoch != e.image.position.Epoch || p.Offset != pos.Offset {
			return centrifuge.ErrorUnrecoverablePosition
		}
		if pos.Offset <= e.image.position.Offset {
			return nil
		}
		if pos.Offset-e.image.position.Offset != 1 {
			return centrifuge.ErrorUnrecoverablePosition
		}
		keep = e.keep
	}
	if err := e.image.put(b, clonePub(p), keep); err != nil {
		return err
	}
	e.revision++
	e.image.position = pos
	return nil
}

func (b *Broker) refresh(parent context.Context, e *entry, periodic bool) error {
	e.mu.Lock()
	ready := e.valid && !e.refreshing
	e.mu.Unlock()
	if ready && !periodic {
		return nil
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return context.Canceled
	}
	b.wg.Add(1)
	b.mu.Unlock()
	defer b.wg.Done()
	ctx, cancel := context.WithTimeout(parent, b.cfg.LoadTimeout.ToDuration())
	defer cancel()
	stop := context.AfterFunc(b.ctx, cancel)
	defer stop()
	select {
	case e.gate <- struct{}{}:
		defer func() { <-e.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	e.mu.Lock()
	if e.valid && !periodic {
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	select {
	case b.workers <- struct{}{}:
		defer func() { <-b.workers }()
	case <-ctx.Done():
		return ctx.Err()
	}

	e.mu.Lock()
	e.refreshing = true
	e.overflow = false
	incremental := e.valid && e.streamed
	e.mu.Unlock()
	var err error
	if incremental {
		err = b.catchUp(ctx, e)
	}
	if !incremental || errors.Is(err, centrifuge.ErrorUnrecoverablePosition) {
		err = b.load(ctx, e)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshing = false
	if err == nil && e.overflow {
		err = centrifuge.ErrorUnrecoverablePosition
	}
	for _, u := range e.pending {
		b.budget.reserve(-pubCost(u.pub))
		if err == nil {
			err = e.apply(&b.budget, u.pub, u.pos)
		}
	}
	e.pending = nil
	e.valid = err == nil
	if !e.valid {
		b.budget.reserve(-e.image.cost)
		e.image = state{}
	}
	return err
}

func (b *Broker) load(ctx context.Context, e *entry) error {
	next := state{entries: make(map[string]*centrifuge.Publication)}
	defer func() { b.budget.reserve(-next.cost) }()
	opts := centrifuge.MapReadStateOptions{Limit: b.cfg.SyncBatchSize}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := b.MapBroker.ReadState(ctx, e.name, opts)
		if err != nil {
			return err
		}
		if opts.Revision == nil {
			next.position = page.Position
			opts.Revision = &next.position
		}
		if page.Position.Epoch != next.position.Epoch {
			return centrifuge.ErrorUnrecoverablePosition
		}
		for _, p := range page.Publications {
			if err := next.put(&b.budget, clonePub(p), 0); err != nil {
				return err
			}
		}
		if page.Cursor == "" {
			break
		}
		if page.Cursor == opts.Cursor {
			return errors.New("map cache: primary returned a repeated state cursor")
		}
		opts.Cursor = page.Cursor
	}
	if e.streamed && next.position.Offset > 0 {
		if err := b.seedTail(ctx, e, &next); err != nil {
			return err
		}
	}
	e.mu.Lock()
	b.budget.reserve(-e.image.cost)
	e.revision++
	e.image = next
	next.cost = 0
	// A multi-page bootstrap isn't visible until the stream catches up from
	// the position of its first page and buffered notifications are replayed.
	e.valid = false
	e.mu.Unlock()
	if e.streamed && opts.Cursor != "" {
		return b.catchUp(ctx, e)
	}
	return nil
}

// Read at most the retained window ending at the snapshot's first position.
// An older, already trimmed prefix is unnecessary for reconstructing state.
func (b *Broker) seedTail(ctx context.Context, e *entry, s *state) error {
	top := s.position.Offset
	since := s.position
	since.Offset -= min(top, uint64(e.keep))
	for since.Offset < top {
		if err := ctx.Err(); err != nil {
			return err
		}
		count := min(uint64(b.cfg.SyncBatchSize), top-since.Offset)
		page, err := b.MapBroker.ReadStream(ctx, e.name, centrifuge.MapReadStreamOptions{Filter: centrifuge.StreamFilter{Since: &since, Limit: int(count)}})
		if err != nil {
			return err
		}
		if page.Position.Epoch != since.Epoch {
			return centrifuge.ErrorUnrecoverablePosition
		}
		if len(page.Publications) == 0 {
			break
		}
		for _, p := range page.Publications {
			if p.Offset <= since.Offset {
				return centrifuge.ErrorUnrecoverablePosition
			}
			if p.Offset > top {
				break
			}
			if len(s.history) > 0 && p.Offset != since.Offset+1 {
				return centrifuge.ErrorUnrecoverablePosition
			}
			cost := pubCost(p)
			if !b.budget.reserve(cost) {
				return centrifuge.ErrorLimitExceeded
			}
			s.cost += cost
			s.history = append(s.history, clonePub(p))
			since.Offset = p.Offset
		}
		if page.Publications[len(page.Publications)-1].Offset > top {
			break
		}
	}
	if since.Offset != top {
		// An expired tail cannot answer a later forward read.
		for _, p := range s.history {
			cost := pubCost(p)
			b.budget.reserve(-cost)
			s.cost -= cost
		}
		s.history = nil
	}
	return nil
}

func (b *Broker) catchUp(ctx context.Context, e *entry) error {
	e.mu.Lock()
	since := e.image.position
	e.mu.Unlock()
	var target uint64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := b.MapBroker.ReadStream(ctx, e.name, centrifuge.MapReadStreamOptions{Filter: centrifuge.StreamFilter{Since: &since, Limit: b.cfg.SyncBatchSize}})
		if err != nil {
			return err
		}
		if page.Position.Epoch != since.Epoch || page.Position.Offset < since.Offset {
			return centrifuge.ErrorUnrecoverablePosition
		}
		if target == 0 {
			target = page.Position.Offset
		}
		if since.Offset >= target {
			return nil
		}
		if len(page.Publications) == 0 {
			return centrifuge.ErrorUnrecoverablePosition
		}
		e.mu.Lock()
		for _, p := range page.Publications {
			if p.Offset != since.Offset+1 {
				err = centrifuge.ErrorUnrecoverablePosition
				break
			}
			since.Offset = p.Offset
			if err = e.apply(&b.budget, p, since); err != nil {
				break
			}
			if since.Offset >= target {
				break
			}
		}
		e.mu.Unlock()
		if err != nil {
			return err
		}
		if since.Offset >= target {
			return nil
		}
	}
}

func (b *Broker) maintain() {
	interval := b.cfg.SyncInterval.ToDuration()
	idle := b.cfg.IdleTimeout.ToDuration()
	tick := interval
	if idle > 0 {
		tick = min(idle, interval)
	}
	next := time.Now().Add(interval)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-b.ctx.Done():
			return
		case now := <-t.C:
			syncDue := !now.Before(next)
			b.mu.Lock()
			var active []*entry
			for _, e := range b.entries {
				if e.users == 0 && idle > 0 && now.Sub(e.last) >= idle {
					if err := b.evict(e); err != nil {
						log.Warn().Err(err).Msg("map cache unsubscribe failed")
					}
				} else if syncDue {
					e.users++
					active = append(active, e)
				}
			}
			b.mu.Unlock()
			if syncDue {
				b.syncEntries(active)
				next = now.Add(interval)
			}
		}
	}
}

func (b *Broker) syncEntries(entries []*entry) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	for range min(len(entries), b.cfg.SyncConcurrency) {
		wg.Go(func() {
			for {
				mu.Lock()
				if len(entries) == 0 {
					mu.Unlock()
					return
				}
				e := entries[len(entries)-1]
				entries = entries[:len(entries)-1]
				mu.Unlock()
				err := b.refresh(b.ctx, e, true)
				b.release(e)
				if err != nil && b.ctx.Err() == nil {
					log.Debug().Err(err).Msg("map cache reconciliation deferred")
				}
			}
		})
	}
	wg.Wait()
}
