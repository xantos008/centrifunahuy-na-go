// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"bytes"
	"sync/atomic"
)

const sharedPollLatestDataLimit = 128 << 20 // Retained payload bytes per node.

type sharedPollDataBudget struct {
	limit int64 // Immutable once workers start.
	used  atomic.Int64
}

func (b *sharedPollDataBudget) grow(delta int64) bool {
	for used := b.used.Load(); delta <= b.limit-used; used = b.used.Load() {
		if b.used.CompareAndSwap(used, used+delta) {
			return true
		}
	}
	return false
}

// setLatestData replaces the retained payload. The caller holds s.mu.
// On budget exhaustion, the latest version is tracked without retaining bytes.
func (s *sharedPollChannelState) setLatestData(entry *sharedPollTrackedEntry, data []byte) {
	delta := int64(len(data) - len(entry.data))
	if delta > 0 && !s.dataBudget.grow(delta) {
		delta = -int64(len(entry.data))
		data = nil
	}
	entry.data = bytes.Clone(data)
	if delta < 0 {
		s.dataBudget.used.Add(delta)
	}
}

// deleteEntry releases any retained bytes. The caller holds s.mu.
func (s *sharedPollChannelState) deleteEntry(key string) {
	if entry := s.itemIndex[key]; entry != nil {
		s.setLatestData(entry, nil)
		delete(s.itemIndex, key)
	}
}
