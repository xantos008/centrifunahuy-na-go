// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package revocation

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"time"

	"github.com/centrifugal/centrifuge"
)

// Memory replicas compare fingerprints before transferring a bucket. Each
// event has a total order even when two API nodes change one key concurrently.
const bucketCount = 256
const maxBucketEntries = 1024
const pageSize = 32

type change struct {
	Rule
	Removed bool   `json:"removed,omitempty"`
	Stamp   int64  `json:"stamp"`
	Node    string `json:"node"`
	// Keep the winning version until every superseded rule would have expired.
	KeepUntil int64 `json:"keep_until,omitempty"`
}
type fingerprint [sha256.Size]byte
type replica struct {
	entries [bucketCount]map[Key]change
	sums    [bucketCount]fingerprint
	count   int
}

func newReplica() *replica { return &replica{} }
func bucketFor(k Key) byte {
	return sha256.Sum256([]byte(k.Subject + "\x00" + k.Channel))[0]
}
func (s *replica) get(k Key) Rule {
	e := s.entries[bucketFor(k)][k]
	if e.Removed {
		return Rule{}
	}
	return e.Rule
}
func (s *replica) toggle(b byte, e change) {
	encoded, _ := json.Marshal(e) // all fields are concrete strings, integers or booleans
	sum := sha256.Sum256(encoded)
	for i, v := range sum {
		s.sums[b][i] ^= v
	}
}
func (s *replica) prune(now int64) {
	for b, entries := range s.entries {
		for key, e := range entries {
			if e.KeepUntil != 0 && e.KeepUntil <= now {
				s.toggle(byte(b), e)
				delete(entries, key)
				s.count--
			}
		}
	}
}
func (s *replica) put(e change, now int64) error {
	key := Key{e.Subject, e.Channel}
	b := bucketFor(key)
	entries := s.entries[b]
	old, exists := entries[key]
	if exists {
		winner := e
		oldWins := old.Stamp > e.Stamp || old.Stamp == e.Stamp && old.Node >= e.Node
		// Compare at the later mutation's issue time, so reordering or a
		// delayed snapshot cannot change the comparison at expiry.
		at := max(old.Stamp, e.Stamp) / int64(time.Second)
		if e.Kind == Invalidate && old.Before != e.Before &&
			(old.Expires == 0 || old.Expires > at) && (e.Expires == 0 || e.Expires > at) {
			oldWins = old.Before > e.Before
		}
		if oldWins {
			winner = old
		}
		if old.KeepUntil == 0 || e.KeepUntil == 0 {
			winner.KeepUntil = 0
		} else {
			winner.KeepUntil = max(old.KeepUntil, e.KeepUntil)
		}
		if old == winner {
			return nil
		}
		e = winner
	}
	if e.KeepUntil != 0 && e.KeepUntil <= now {
		return nil
	}
	if !exists {
		if len(entries) >= maxBucketEntries || s.count >= maxEntries {
			s.prune(now)
			if len(entries) >= maxBucketEntries || s.count >= maxEntries {
				return ErrCapacity
			}
		}
		if entries == nil {
			entries = make(map[Key]change)
			s.entries[b] = entries
		}
		s.count++
	} else {
		s.toggle(b, old)
	}
	entries[key] = e
	s.toggle(b, e)
	return nil
}
func (m *Manager) merge(t *table, e change) error {
	m.clockMu.Lock()
	m.clock = max(m.clock, e.Stamp)
	m.clockMu.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.memory.put(e, time.Now().Unix())
}
func (m *Manager) snapshotReply(t *table, req message) centrifuge.SurveyReply {
	if t.memory == nil {
		return centrifuge.SurveyReply{Code: 1}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var data []byte
	switch req.Action {
	case "digest":
		data = make([]byte, 0, bucketCount*sha256.Size)
		for _, sum := range t.memory.sums {
			data = append(data, sum[:]...)
		}
	case "bucket":
		if req.Bucket < 0 || req.Bucket >= bucketCount || req.Offset < 0 || req.Offset > maxBucketEntries {
			return centrifuge.SurveyReply{Code: 1}
		}
		entries := t.memory.entries[req.Bucket]
		keys := make([]Key, 0, len(entries))
		for key := range entries {
			keys = append(keys, key)
		}
		slices.SortFunc(keys, func(a, b Key) int {
			if n := cmp.Compare(a.Subject, b.Subject); n != 0 {
				return n
			}
			return cmp.Compare(a.Channel, b.Channel)
		})
		page := make([]change, 0, pageSize)
		for _, key := range keys[min(req.Offset, len(keys)):min(req.Offset+pageSize, len(keys))] {
			page = append(page, entries[key])
		}
		data, _ = json.Marshal(page)
	default:
		return centrifuge.SurveyReply{Code: 1}
	}
	return centrifuge.SurveyReply{Data: data}
}
func (m *Manager) syncMemory(ctx context.Context, k Kind, t *table) error {
	t.mu.Lock()
	t.memory.prune(time.Now().Unix())
	sums := t.memory.sums
	t.mu.Unlock()
	replies, err := m.send(ctx, message{Action: "digest", Kind: k}, "")
	if err != nil {
		return err
	}
	for id, r := range replies {
		if id == m.node.ID() {
			continue
		}
		if len(r.Data) != bucketCount*sha256.Size {
			return ErrInvalid
		}
		for b := range bucketCount {
			sum := fingerprint(r.Data[b*sha256.Size : (b+1)*sha256.Size])
			if sum == (fingerprint{}) || sum == sums[b] {
				continue
			}
			if err := m.syncBucket(ctx, k, t, b, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) syncBucket(ctx context.Context, k Kind, t *table, bucket int, peer string) error {
	for offset := 0; offset < maxBucketEntries; offset += pageSize {
		pages, err := m.send(ctx, message{Action: "bucket", Kind: k, Bucket: bucket, Offset: offset}, peer)
		if err != nil {
			return err
		}
		var page []change
		if err := json.Unmarshal(pages[peer].Data, &page); err != nil {
			return err
		}
		if len(page) > pageSize {
			return ErrInvalid
		}
		for _, e := range page {
			if e.Kind != k || !e.validMemory() || int(bucketFor(Key{e.Subject, e.Channel})) != bucket {
				return ErrInvalid
			}
			if err := m.merge(t, e); err != nil {
				return err
			}
		}
		if len(page) < pageSize {
			break
		}
	}
	return nil
}

func (e change) validMemory() bool {
	return e.valid(e.Removed) && e.Stamp > 0 && len(e.Node) > 0 && len(e.Node) <= 128 &&
		(e.KeepUntil == 0 || e.Expires != 0 && e.KeepUntil >= e.Expires)
}
