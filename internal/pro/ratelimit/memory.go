// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package ratelimit

import (
	"container/heap"
	"sync"
	"time"
)

// One balance per interval. Debit the vector only when every bucket permits
// the request, so a denied long-window bucket does not drain shorter ones.
type balance struct {
	at   time.Time
	used []float64
}

func (b *balance) allow(now time.Time, r *rule) bool {
	if b.used == nil {
		b.used = make([]float64, len(r.buckets))
		b.at = now
	}
	elapsed := now.Sub(b.at)
	if elapsed > 0 {
		for i, spec := range r.buckets {
			refill := float64(spec.Rate) * float64(elapsed) / float64(spec.Interval.ToDuration())
			b.used[i] = max(0, b.used[i]-refill)
		}
		b.at = now
	}
	for i, used := range b.used {
		if used+1 > float64(r.buckets[i].Rate) {
			return false
		}
	}
	for i := range b.used {
		b.used[i]++
	}
	return true
}

// Expired state can be discarded once all of a rule's buckets would be full.
// A fixed cap also bounds simultaneous distinct subjects during an interval.
const usersPerShard = 4096

type userKey struct {
	user [32]byte
	rule *rule
}

type userEntry struct {
	key     userKey
	balance balance
	expires time.Time
	index   int
}

type expiryQueue []*userEntry

func (h expiryQueue) Len() int { return len(h) }

func (h expiryQueue) Less(i, j int) bool { return h[i].expires.Before(h[j].expires) }

func (h expiryQueue) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}

func (h *expiryQueue) Push(v any) {
	e := v.(*userEntry)
	e.index = len(*h)
	*h = append(*h, e)
}

func (h *expiryQueue) Pop() any {
	list := *h
	n := len(list) - 1
	e := list[n]
	list[n] = nil
	*h = list[:n]
	return e
}

type userShard struct {
	mu      sync.Mutex
	entries map[userKey]*userEntry
	expiry  expiryQueue
}

type users [32]userShard

func (s *userShard) prune(now time.Time, limit int) {
	for n := 0; n < limit && len(s.expiry) > 0 && !s.expiry[0].expires.After(now); n++ {
		e := heap.Pop(&s.expiry).(*userEntry)
		delete(s.entries, e.key)
	}
}

func (u *users) allow(user [32]byte, r *rule) bool {
	s := &u[int(user[0])%len(u)]
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	key := userKey{user, r}
	e := s.entries[key]
	if e == nil {
		s.prune(now, 8)
		if len(s.entries) >= usersPerShard {
			return false
		}
		if s.entries == nil {
			s.entries = make(map[userKey]*userEntry)
		}
		e = &userEntry{key: key, expires: now.Add(r.ttl)}
		s.entries[key] = e
		heap.Push(&s.expiry, e)
	} else {
		e.expires = now.Add(r.ttl)
		heap.Fix(&s.expiry, e.index)
	}
	return e.balance.allow(now, r)
}
