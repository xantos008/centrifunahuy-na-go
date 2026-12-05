// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol/cfjson"
	"github.com/rs/zerolog/log"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/mapcache"
)

const fullStateIdle = 30 * time.Second

var errInvalidFullStateValue = errors.New("map full-state values must be valid JSON")

type mapFullState struct {
	config *config.Container
	groups []*fullStateGroup
	cache  func(string) *mapcache.Broker
}

// Each configured prefix has one worker regardless of the number of derived channels.
type fullStateGroup struct {
	prefix   string
	interval time.Duration
	hub      *centrifuge.Hub

	mu       sync.Mutex
	channels map[string]*fullStateChannel
	stopped  bool
}

type fullStateChannel struct {
	target, source string

	mu        sync.Mutex
	closed    bool
	cache     *mapcache.Broker
	unpin     func()
	previous  []byte
	revision  uint64
	idleSince time.Time
	failed    bool
}

func newMapFullState(container *config.Container, cache func(string) *mapcache.Broker) *mapFullState {
	manager := &mapFullState{config: container, cache: cache}
	add := func(opts configtypes.ChannelOptions) {
		if opts.Map.FullStateChannelPrefix == "" {
			return
		}
		manager.groups = append(manager.groups, &fullStateGroup{
			prefix: opts.Map.FullStateChannelPrefix, interval: opts.Map.FullStateInterval(),
		})
	}
	channel := container.ConfigRef().Channel
	add(channel.WithoutNamespace)
	for _, ns := range channel.Namespaces {
		add(ns.ChannelOptions)
	}
	if len(manager.groups) == 0 {
		return nil
	}
	return manager
}

func (a *App) fullStateCache(channel string) *mapcache.Broker {
	opts, ok, _ := a.container.ChannelOptionsRef(channel)
	if !ok {
		return nil
	}
	return a.mapCaches[opts.Map.BrokerName]
}

func (m *mapFullState) start(node *centrifuge.Node, lifecycle *Lifecycle) {
	for _, group := range m.groups {
		group.hub = node.Hub()
		lifecycle.Go("map full-state ticks", group.run)
	}
}

func (m *mapFullState) resolve(target string) centrifuge.FullStateSnapshot {
	for _, group := range m.groups {
		source, ok := strings.CutPrefix(target, group.prefix)
		if ok {
			return func(ctx context.Context) ([]byte, bool, func(), error) {
				if err := m.validateRoute(group.prefix, target, source); err != nil {
					return nil, false, nil, err
				}
				cache := m.cache(source)
				if cache == nil {
					return nil, false, nil, centrifuge.ErrorNotAvailable
				}
				return group.snapshot(ctx, target, source, cache)
			}
		}
	}
	return nil
}

func (m *mapFullState) validateRoute(prefix, target, source string) error {
	if source == "" {
		return centrifuge.ErrorUnknownChannel
	}
	_, rest, from, found, err := m.config.ChannelOptions(source)
	if err != nil || !found || from.Map.FullStateChannelPrefix != prefix {
		return centrifuge.ErrorUnknownChannel
	}
	if valid, err := m.config.ValidChannelName(source, rest, from); err != nil || !valid {
		return centrifuge.ErrorUnknownChannel
	}
	to, found, err := m.config.ChannelOptionsRef(target)
	if err != nil || !found || (to.SubscriptionType != "" && to.SubscriptionType != "stream") ||
		!slices.Contains(to.AllowedDeltaTypes, centrifuge.DeltaTypeFossil) {
		return centrifuge.ErrorNotAvailable
	}
	return nil
}

func (g *fullStateGroup) channel(target, source string) *fullStateChannel {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return nil
	}
	state := g.channels[target]
	if state == nil {
		if g.channels == nil {
			g.channels = make(map[string]*fullStateChannel)
		}
		state = &fullStateChannel{target: target, source: source}
		g.channels[target] = state
	}
	return state
}

func (g *fullStateGroup) snapshot(ctx context.Context, target, source string, cache *mapcache.Broker) ([]byte, bool, func(), error) {
	var state *fullStateChannel
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, nil, err
		}
		state = g.channel(target, source)
		if state == nil {
			return nil, false, nil, centrifuge.ErrorNotAvailable
		}
		state.mu.Lock()
		if !state.closed {
			break
		}
		state.mu.Unlock()
	}

	if state.unpin == nil {
		unpin, err := cache.AcquireFullState(ctx, source)
		if err != nil {
			g.removeLocked(state)
			state.mu.Unlock()
			return nil, false, nil, err
		}
		state.cache = cache
		state.unpin = unpin
	}
	data, revision, err := state.read(ctx, 0)
	if err != nil {
		if state.previous == nil {
			g.removeLocked(state)
		}
		state.mu.Unlock()
		return nil, false, nil, err
	}
	if state.previous == nil || g.hub.NumSubscribers(target) == 0 {
		state.previous = data
		state.revision = revision
	}
	state.idleSince = time.Time{}
	return data, bytes.Equal(data, state.previous), state.mu.Unlock, nil
}

func (g *fullStateGroup) run(ctx context.Context) {
	ticker := time.NewTicker(g.interval)
	defer ticker.Stop()
	var idleTicks <-chan time.Time
	if g.interval > time.Second {
		idle := time.NewTicker(time.Second)
		defer idle.Stop()
		idleTicks = idle.C
	}

	var channels []*fullStateChannel
	for {
		var now time.Time
		produce := true
		select {
		case <-ctx.Done():
			g.mu.Lock()
			g.stopped = true
			channels = slices.AppendSeq(channels[:0], maps.Values(g.channels))
			g.mu.Unlock()
			for _, state := range channels {
				state.mu.Lock()
				g.removeLocked(state)
				state.mu.Unlock()
			}
			return
		case now = <-idleTicks:
			produce = false
		case now = <-ticker.C:
		}
		g.mu.Lock()
		channels = slices.AppendSeq(channels[:0], maps.Values(g.channels))
		g.mu.Unlock()
		for _, state := range channels {
			g.tick(ctx, state, now, produce)
		}
		clear(channels)
		if len(channels) == 0 {
			channels = nil
		}
	}
}

func (g *fullStateGroup) tick(ctx context.Context, state *fullStateChannel, now time.Time, produce bool) {
	// A cold cache load for one channel must not delay snapshots for the others.
	if !state.mu.TryLock() {
		return
	}
	defer state.mu.Unlock()
	if state.closed || state.unpin == nil {
		return
	}
	if g.hub.NumSubscribers(state.target) == 0 {
		if state.idleSince.IsZero() {
			state.idleSince = now
		} else if now.Sub(state.idleSince) >= fullStateIdle {
			g.removeLocked(state)
		}
		return
	}
	state.idleSince = time.Time{}
	if !produce {
		return
	}
	data, revision, err := state.read(ctx, state.revision)
	if err == nil && data == nil {
		return
	}
	if err == nil && !bytes.Equal(data, state.previous) {
		err = g.hub.BroadcastFullState(state.target, data, state.previous)
		if err == nil {
			state.previous = data
		}
	}
	if err == nil || errors.Is(err, errInvalidFullStateValue) {
		// An invalid value only needs to be examined once per cache revision.
		// Its removal or replacement will advance the revision and resume ticks.
		state.revision = revision
	}
	if err != nil && !state.failed && ctx.Err() == nil {
		log.Warn().Err(err).Str("channel", state.target).Msg("map full-state tick failed")
	}
	state.failed = err != nil
}

func (g *fullStateGroup) removeLocked(state *fullStateChannel) {
	if state.closed {
		return
	}
	if state.unpin != nil {
		state.unpin()
	}
	state.previous = nil
	state.closed = true
	g.mu.Lock()
	delete(g.channels, state.target)
	if len(g.channels) == 0 {
		g.channels = nil
	}
	g.mu.Unlock()
}

func (state *fullStateChannel) read(ctx context.Context, after uint64) ([]byte, uint64, error) {
	entries, revision, err := state.cache.FullState(ctx, state.source, after)
	if err != nil || after != 0 && after == revision {
		return nil, revision, err
	}
	data, err := encodeFullState(entries)
	return data, revision, err
}

func encodeFullState(entries []*centrifuge.Publication) ([]byte, error) {
	ordered := make([]*centrifuge.Publication, 0, len(entries))
	size := 2
	for _, entry := range entries {
		if !entry.Removed {
			ordered = append(ordered, entry)
			size += len(entry.Key) + len(entry.Data) + 6
		}
	}
	slices.SortFunc(ordered, func(a, b *centrifuge.Publication) int {
		return strings.Compare(a.Key, b.Key)
	})
	var frame bytes.Buffer
	frame.Grow(size)
	frame.WriteByte('[')
	for i, entry := range ordered {
		if i > 0 {
			frame.WriteByte(',')
		}
		frame.WriteByte('[')
		frame.Write(cfjson.AppendString(frame.AvailableBuffer(), entry.Key))
		frame.WriteByte(',')
		if entry.Data == nil {
			frame.WriteString("null")
		} else if !utf8.Valid(entry.Data) || json.Compact(&frame, entry.Data) != nil {
			return nil, errInvalidFullStateValue
		}
		frame.WriteByte(']')
	}
	frame.WriteByte(']')
	return frame.Bytes(), nil
}
