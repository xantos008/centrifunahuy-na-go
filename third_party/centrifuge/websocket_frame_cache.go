// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"container/list"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge/internal/convert"
	"github.com/centrifugal/centrifuge/internal/websocket"
)

// One handler has one compressor level and negotiates no context takeover.
// The opcode distinguishes text and binary messages with identical payloads.
type compressedFrameKey struct {
	opcode  int
	payload string
}

type compressedFrameEntry struct {
	key     compressedFrameKey
	frame   websocket.CompressedServerFrame
	expires time.Time
	weight  int64
}

type compressedFrameCache struct {
	mu           sync.Mutex
	entries      map[compressedFrameKey]*list.Element
	oldest       list.List
	used, budget int64
}

// Charge for the map slot, list node and entry in addition to retained buffers.
const compressedFrameEntryOverhead = 256

func newCompressedFrameCache(budget int64) *compressedFrameCache {
	return &compressedFrameCache{entries: make(map[compressedFrameKey]*list.Element), budget: budget}
}

func (c *compressedFrameCache) canFitKey(data []byte) bool {
	return int64(len(data)) < c.budget-compressedFrameEntryOverhead
}

func (c *compressedFrameCache) get(opcode int, data []byte) (websocket.CompressedServerFrame, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[compressedFrameKey{opcode, convert.BytesToString(data)}]
	if e != nil {
		entry := e.Value.(*compressedFrameEntry)
		if time.Now().Before(entry.expires) {
			return entry.frame, true
		}
		c.remove(e)
	}
	return websocket.CompressedServerFrame{}, false
}

func (c *compressedFrameCache) add(opcode int, data []byte, frame websocket.CompressedServerFrame) {
	weight := int64(frame.RetainedBytes()) + int64(len(data)) + compressedFrameEntryOverhead
	if weight > c.budget {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[compressedFrameKey{opcode, convert.BytesToString(data)}]; exists {
		return
	}
	for c.used > c.budget-weight {
		c.remove(c.oldest.Front())
	}
	key := compressedFrameKey{opcode, string(data)} // Own the key beyond this write.
	entry := &compressedFrameEntry{key: key, frame: frame, expires: time.Now().Add(time.Second), weight: weight}
	c.entries[key] = c.oldest.PushBack(entry)
	c.used += weight
}

func (c *compressedFrameCache) remove(e *list.Element) {
	entry := e.Value.(*compressedFrameEntry)
	delete(c.entries, entry.key)
	c.oldest.Remove(e)
	c.used -= entry.weight
}
