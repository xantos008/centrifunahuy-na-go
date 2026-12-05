// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package mapcache

import (
	"bytes"
	"maps"
	"slices"
	"sort"
	"sync/atomic"

	"github.com/centrifugal/centrifuge"
)

// Charge retained payloads, tags and metadata as well as a nonzero cost per
// channel and key. The independent budget also applies to pinned channels and
// configurations which opt out of the channel-count and idle limits.
const defaultBudget = 128 << 20

type budget struct {
	used  atomic.Int64
	limit int64
}

func (b *budget) reserve(n int64) bool {
	for {
		used := b.used.Load()
		if n > b.limit-used {
			return false
		}
		if b.used.CompareAndSwap(used, used+n) {
			return true
		}
	}
}

func pubCost(p *centrifuge.Publication) int64 {
	n := 256 + len(p.Key) + len(p.Data) + len(p.Epoch) + len(p.Channel)
	for k, v := range p.Tags {
		n += len(k) + len(v) + 64
	}
	if p.Info != nil {
		n += 96 + len(p.Info.ClientID) + len(p.Info.UserID) + len(p.Info.ConnInfo) + len(p.Info.ChanInfo)
	}
	return int64(n)
}

func clonePub(p *centrifuge.Publication) *centrifuge.Publication {
	c := *p
	c.Data = bytes.Clone(p.Data)
	c.Tags = maps.Clone(p.Tags)
	if p.Info != nil {
		info := *p.Info
		info.ConnInfo = bytes.Clone(info.ConnInfo)
		info.ChanInfo = bytes.Clone(info.ChanInfo)
		c.Info = &info
	}
	return &c
}

type state struct {
	entries  map[string]*centrifuge.Publication
	keys     []string
	position centrifuge.StreamPosition
	history  []*centrifuge.Publication
	head     int
	cost     int64
}

// The state and bounded tail share immutable publications. Charge each
// reference conservatively so either can be replaced independently.
func (s *state) put(b *budget, p *centrifuge.Publication, keep int) error {
	old := s.entries[p.Key]
	var delta int64
	if old != nil {
		delta -= pubCost(old)
	}
	if !p.Removed {
		delta += pubCost(p)
	}
	if keep > 0 {
		delta += pubCost(p)
		if len(s.history) == keep {
			delta -= pubCost(s.history[s.head])
		}
	}
	if !b.reserve(delta) {
		return centrifuge.ErrorLimitExceeded
	}
	s.cost += delta
	if old == nil || p.Removed {
		s.keys = nil
	}
	if p.Removed {
		delete(s.entries, p.Key)
	} else {
		s.entries[p.Key] = p
	}
	if keep > 0 {
		if len(s.history) < keep {
			s.history = append(s.history, p)
		} else {
			s.history[s.head] = p
			s.head = (s.head + 1) % keep
		}
	}
	return nil
}

func (s *state) page(opts centrifuge.MapReadStateOptions) (centrifuge.MapStateResult, error) {
	out := centrifuge.MapStateResult{Position: s.position}
	if opts.Revision != nil && opts.Revision.Epoch != s.position.Epoch {
		return out, centrifuge.ErrorUnrecoverablePosition
	}
	if opts.Key != "" {
		if p := s.entries[opts.Key]; p != nil {
			out.Publications = []*centrifuge.Publication{clonePub(p)}
		}
		return out, nil
	}
	if opts.Limit == 0 {
		return out, nil
	}
	if s.keys == nil {
		s.keys = slices.Sorted(maps.Keys(s.entries))
	}
	begin := 0
	if opts.Cursor != "" {
		begin = sort.Search(len(s.keys), func(i int) bool { return s.keys[i] > opts.Cursor })
	}
	keys := s.keys[begin:]
	if opts.Limit > 0 && len(keys) > opts.Limit {
		keys = keys[:opts.Limit]
		out.Cursor = cachedCursor + keys[len(keys)-1]
	}
	out.Publications = make([]*centrifuge.Publication, len(keys))
	for i, k := range keys {
		out.Publications[i] = clonePub(s.entries[k])
	}
	return out, nil
}

func (s *state) stream(f centrifuge.StreamFilter, oldest int64) (centrifuge.MapStreamResult, bool) {
	out := centrifuge.MapStreamResult{Position: s.position}
	if f.Reverse || f.Since == nil || f.Since.Epoch != "" && f.Since.Epoch != s.position.Epoch || f.Since.Offset > s.position.Offset {
		return out, false
	}
	diff := s.position.Offset - f.Since.Offset
	if f.Limit == 0 || diff == 0 {
		return out, true
	}
	if diff > uint64(len(s.history)) {
		return out, false
	}
	start := len(s.history) - int(diff)
	first := s.history[(s.head+start)%len(s.history)]
	if first.Time > 0 && first.Time < oldest {
		return out, false
	}
	count := int(diff)
	if f.Limit > 0 {
		count = min(count, f.Limit)
	}
	out.Publications = make([]*centrifuge.Publication, count)
	for i := range count {
		out.Publications[i] = clonePub(s.history[(s.head+start+i)%len(s.history)])
	}
	return out, true
}
