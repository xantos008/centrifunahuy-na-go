// Modified by the Cedrazeka authors, 2026. See NOTICE.

package centrifuge

import (
	"math/bits"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge/internal/queue"
	"github.com/centrifugal/centrifuge/internal/timers"
)

type writerConfig struct {
	WriteManyFn        func(...queue.Item) error
	WriteFn            func(item queue.Item) error
	MaxQueueSize       int
	MaxMessagesInFrame int
}

// writer helps to manage per-connection message byte queue.
type writer struct {
	mu       sync.Mutex
	config   writerConfig
	messages *queue.Queue
	closed   bool
	closeCh  chan struct{}

	// Timer-driven mode fields (when writeDelay > 0 and useWriteTimer is true).
	timerMode   bool
	writeDelay  time.Duration
	shrinkDelay time.Duration

	// Producers use timerMu to schedule a flush without waiting for a transport
	// write. A pending or running flush is responsible for scheduling its successor.
	timerMu        sync.Mutex
	flushTimer     *time.Timer
	timerScheduled bool
}

func newWriter(config writerConfig, queueInitialCap int) *writer {
	if queueInitialCap == 0 {
		queueInitialCap = 2
	}
	if config.MaxMessagesInFrame == 0 {
		config.MaxMessagesInFrame = defaultMaxMessagesInFrame
	}
	w := &writer{
		config:   config,
		messages: queue.New(queueInitialCap),
		closeCh:  make(chan struct{}),
	}
	return w
}

const (
	defaultMaxMessagesInFrame = 16

	// defaultQueueShrinkDelay is used when a batching writer does not specify
	// QueueShrinkDelay. Shrink is evaluated straight after a drain, when the
	// queue is empty by construction, so shrinking on the spot discards the ring
	// the writer had just filled and the next frame rebuilds it by doubling.
	// Deferring the decision lets it settle: under load the timer keeps
	// resetting, and once the connection goes quiet it fires and the capacity is
	// released in full. Callers wanting the old immediate behaviour pass a
	// negative QueueShrinkDelay.
	defaultQueueShrinkDelay = time.Second
)

// effectiveShrinkDelay resolves the configured QueueShrinkDelay. Zero means
// "unset" and gets defaultQueueShrinkDelay; a negative value means the caller
// explicitly wants the queue shrunk immediately after every drain.
func effectiveShrinkDelay(configured time.Duration) time.Duration {
	if configured == 0 {
		return defaultQueueShrinkDelay
	}
	if configured < 0 {
		return 0
	}
	return configured
}

func (w *writer) waitSendMessage(maxMessagesInFrame int, writeDelay time.Duration, shrinkDelay time.Duration) bool {
	// Wait for message from the queue.
	if !w.messages.Wait() {
		return false
	}

	if writeDelay > 0 {
		if maxMessagesInFrame == -1 || w.messages.Len() < maxMessagesInFrame {
			// Only wait if we have not enough messages to fill the frame.
			tm := timers.AcquireTimer(writeDelay)
			select {
			case <-tm.C:
			case <-w.closeCh:
				timers.ReleaseTimer(tm)
				w.messages.FinishCollect(shrinkDelay)
				return false
			}
			timers.ReleaseTimer(tm)
		}

		w.mu.Lock()
		bufSize := maxMessagesInFrame
		if bufSize < 0 || bufSize > maxItemBufLength {
			// Avoid allocating a large slice when the queue has only a few items.
			bufSize = frameSize(bufSize, w.messages.Len())
			if bufSize == 0 {
				w.mu.Unlock()
				w.messages.FinishCollect(shrinkDelay)
				return true
			}
		}

		// Get buffer from tiered pool.
		itemBuf := getItemBuf(bufSize)
		buf := itemBuf.B

		n, ok := w.messages.RemoveManyInto(buf, bufSize)
		if !ok {
			putItemBuf(itemBuf)
			w.mu.Unlock()
			w.messages.FinishCollect(shrinkDelay)
			return !w.messages.Closed()
		}

		items := buf[:n]
		var writeErr error
		if n == 1 {
			writeErr = w.config.WriteFn(items[0])
		} else {
			writeErr = w.config.WriteManyFn(items...)
		}

		putItemBuf(itemBuf)
		w.mu.Unlock()
		w.messages.FinishCollect(shrinkDelay)

		if writeErr != nil {
			// Write failed, transport must close itself, here we just return from routine.
			return false
		}
		return true
	}

	// No batching. Drain into a pooled buffer rather than letting the queue
	// allocate a fresh []Item per drain (RemoveMany does), which on the
	// broadcast path is an allocation per drain per connection. Shrink stays
	// inline in the same critical section, so timing and lock traffic match
	// RemoveMany exactly: shrinkDelay is deliberately NOT consulted here —
	// QueueShrinkDelay is documented to apply only when WriteDelay > 0, and
	// routing this path through FinishCollect would both start honouring it and
	// arm/Reset a timer on every drain.
	w.mu.Lock()

	bufSize := maxMessagesInFrame
	if bufSize < 0 || bufSize > maxItemBufLength {
		bufSize = frameSize(bufSize, w.messages.Len())
		if bufSize == 0 {
			w.mu.Unlock()
			return !w.messages.Closed()
		}
	}

	itemBuf := getItemBuf(bufSize)
	buf := itemBuf.B

	n, ok := w.messages.RemoveManyIntoShrink(buf, bufSize)
	if !ok {
		putItemBuf(itemBuf)
		w.mu.Unlock()
		return !w.messages.Closed()
	}

	items := buf[:n]
	var writeErr error
	if n == 1 {
		writeErr = w.config.WriteFn(items[0])
	} else {
		writeErr = w.config.WriteManyFn(items...)
	}

	putItemBuf(itemBuf)
	w.mu.Unlock()

	if writeErr != nil {
		// Write failed, transport must close itself, here we just return from routine.
		return false
	}
	return true
}

// run supposed to be run in goroutine, this goroutine will be closed as
// soon as queue is closed. When writeDelay > 0, this method is non-blocking
// and uses a timer-driven approach instead of a dedicated goroutine.
func (w *writer) run(writeDelay time.Duration, shrinkDelay time.Duration, useWriteTimer bool) {
	shrinkDelay = effectiveShrinkDelay(shrinkDelay)

	// Timer-driven mode for writeDelay > 0 and useWriteTimer: non-blocking, triggered by enqueue.
	if writeDelay > 0 && useWriteTimer {
		w.mu.Lock()
		w.timerMode = true
		w.writeDelay = writeDelay
		w.shrinkDelay = shrinkDelay
		w.mu.Unlock()
		return
	}

	// Traditional dedicated goroutine mode.
	for {
		if ok := w.waitSendMessage(w.config.MaxMessagesInFrame, writeDelay, shrinkDelay); !ok {
			return
		}
	}
}

// flush is called by the timer in timer-driven mode to batch and write messages
func (w *writer) flush() {
	w.mu.Lock()

	var writeErr error
	if bufSize := frameSize(w.config.MaxMessagesInFrame, w.messages.Len()); bufSize > 0 {
		itemBuf := getItemBuf(bufSize)
		n, _ := w.messages.RemoveManyInto(itemBuf.B, bufSize)
		items := itemBuf.B[:n]
		if n == 1 {
			writeErr = w.config.WriteFn(items[0])
		} else {
			writeErr = w.config.WriteManyFn(items...)
		}
		putItemBuf(itemBuf)
		w.messages.FinishCollect(w.shrinkDelay)
	}

	w.timerMu.Lock()
	w.timerScheduled = false
	if remaining := w.messages.Len(); writeErr == nil && remaining > 0 {
		delay := w.writeDelay
		if w.config.MaxMessagesInFrame > 0 && remaining >= w.config.MaxMessagesInFrame {
			delay = 0
		}
		w.scheduleFlushLocked(delay)
	}
	w.timerMu.Unlock()
	w.mu.Unlock()
}

// scheduleFlushLocked must be called with timerMu held.
func (w *writer) scheduleFlushLocked(delay time.Duration) {
	if w.timerScheduled {
		return
	}
	w.timerScheduled = true
	if w.flushTimer == nil {
		w.flushTimer = time.AfterFunc(delay, w.flush)
	} else {
		w.flushTimer.Reset(delay)
	}
}

func frameSize(limit, available int) int {
	if limit < 0 {
		return available
	}
	return min(limit, available)
}

func (w *writer) scheduleFlush() {
	if !w.timerMode {
		return
	}
	w.timerMu.Lock()
	if !w.closed {
		w.scheduleFlushLocked(w.writeDelay)
	}
	w.timerMu.Unlock()
}

func (w *writer) enqueue(item queue.Item) *Disconnect {
	ok := w.messages.Add(item)
	if !ok {
		return &DisconnectConnectionClosed
	}
	if w.config.MaxQueueSize > 0 && w.messages.Size() > w.config.MaxQueueSize {
		return &DisconnectSlow
	}

	w.scheduleFlush()
	return nil
}

func (w *writer) enqueueMany(item ...queue.Item) *Disconnect {
	ok := w.messages.AddMany(item...)
	if !ok {
		return &DisconnectConnectionClosed
	}
	if w.config.MaxQueueSize > 0 && w.messages.Size() > w.config.MaxQueueSize {
		return &DisconnectSlow
	}

	w.scheduleFlush()
	return nil
}

func (w *writer) close(flushRemaining bool) error {
	return w.closeWithLast(nil, flushRemaining)
}

// closeWithLast closes the writer like close, and with flushRemaining writes
// last (if not nil) after the remaining messages: nothing can be written after
// it, an enqueue fails once the queue is closed.
func (w *writer) closeWithLast(last *queue.Item, flushRemaining bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.timerMu.Lock()
	w.closed = true
	if w.flushTimer != nil {
		w.flushTimer.Stop()
	}
	w.timerMu.Unlock()

	if flushRemaining {
		remaining := w.messages.CloseRemaining()
		if last != nil {
			remaining = append(remaining, *last)
		}
		for len(remaining) > 0 {
			n := frameSize(w.config.MaxMessagesInFrame, len(remaining))
			if err := w.config.WriteManyFn(remaining[:n]...); err != nil {
				break
			}
			remaining = remaining[n:]
		}
	} else {
		w.messages.Close()
	}
	close(w.closeCh)
	return nil
}

const (
	maxItemBufLength = 4096 // 2^12
)

// itemBuf wraps []Item to avoid allocations when using sync.Pool
type itemBuf struct {
	B []queue.Item
}

// pools contain pools for item slices of various capacities (power of 2)
var itemBufPools [13]sync.Pool // supports up to 2^12 = 4096

// nextLogBase2 returns log2(v) rounded up
func nextLogBase2(v uint32) uint32 {
	if v == 0 {
		return 0
	}
	return uint32(32 - bits.LeadingZeros32(v-1))
}

// prevLogBase2 returns log2(v) rounded down
func prevLogBase2(v uint32) uint32 {
	if v == 0 {
		return 0
	}
	next := nextLogBase2(v)
	if v == (1 << next) {
		return next
	}
	return next - 1
}

// getItemBuf returns an itemBuf with capacity >= length
func getItemBuf(length int) *itemBuf {
	if length <= 0 {
		length = defaultMaxMessagesInFrame
	}
	if length > maxItemBufLength {
		return &itemBuf{
			B: make([]queue.Item, length),
		}
	}
	idx := nextLogBase2(uint32(length))
	if v := itemBufPools[idx].Get(); v != nil {
		buf := v.(*itemBuf)
		buf.B = buf.B[:length]
		return buf
	}
	capacity := 1 << idx
	return &itemBuf{
		B: make([]queue.Item, length, capacity),
	}
}

// putItemBuf returns buf to the pool
func putItemBuf(buf *itemBuf) {
	capacity := cap(buf.B)
	if capacity == 0 || capacity > maxItemBufLength {
		return // drop oversized buffers
	}
	idx := prevLogBase2(uint32(capacity))
	// Clear the buffer
	for i := range buf.B {
		buf.B[i] = queue.Item{}
	}
	buf.B = buf.B[:0]
	itemBufPools[idx].Put(buf)
}
