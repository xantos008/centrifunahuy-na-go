// Modified by the Cedrazeka authors, 2026. See NOTICE.

package centrifuge

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/centrifugal/centrifuge/internal/queue"

	"github.com/centrifugal/protocol"
)

var errNoSubscription = errors.New("no subscription to a channel")

// WritePublication allows sending publications to Client subscription directly
// without HUB and Broker semantics. The possible use case is to turn subscription
// to a channel into an individual data stream.
// This API is EXPERIMENTAL and may be changed/removed.
func (c *Client) WritePublication(channel string, publication *Publication, sp StreamPosition) error {
	if !c.IsSubscribed(channel) {
		return errNoSubscription
	}

	pub := pubToProto(publication)
	protoType := c.transport.Protocol().toProto()

	if protoType == protocol.TypeJSON {
		if c.transport.Unidirectional() {
			push := &protocol.Push{Channel: channel, Pub: pub}
			var err error
			jsonPush, err := protocol.DefaultJsonPushEncoder.Encode(push)
			if err != nil {
				go func(c *Client) { c.Disconnect(DisconnectInappropriateProtocol) }(c)
				return err
			}
			return c.writePublicationNoDelta(channel, pub, jsonPush, sp, c.node.getBatchConfig(channel))
		} else {
			push := &protocol.Push{Channel: channel, Pub: pub}
			var err error
			jsonReply, err := protocol.DefaultJsonReplyEncoder.Encode(&protocol.Reply{Push: push})
			if err != nil {
				go func(c *Client) { c.Disconnect(DisconnectInappropriateProtocol) }(c)
				return err
			}
			return c.writePublicationNoDelta(channel, pub, jsonReply, sp, c.node.getBatchConfig(channel))
		}
	} else if protoType == protocol.TypeProtobuf {
		if c.transport.Unidirectional() {
			push := &protocol.Push{Channel: channel, Pub: pub}
			var err error
			protobufPush, err := protocol.DefaultProtobufPushEncoder.Encode(push)
			if err != nil {
				return err
			}
			return c.writePublicationNoDelta(channel, pub, protobufPush, sp, c.node.getBatchConfig(channel))
		} else {
			push := &protocol.Push{Channel: channel, Pub: pub}
			var err error
			protobufReply, err := protocol.DefaultProtobufReplyEncoder.Encode(&protocol.Reply{Push: push})
			if err != nil {
				return err
			}
			return c.writePublicationNoDelta(channel, pub, protobufReply, sp, c.node.getBatchConfig(channel))
		}
	}

	return errors.New("unknown protocol type")
}

// AcquireStorage returns an attached connection storage (a map) and a function to be
// called when the application finished working with the storage map. Be accurate when
// using this API – avoid acquiring storage for a long time - i.e. on the time of IO operations.
// Do the work fast and release with the updated map. The API designed this way to allow
// reading, modifying or fully overriding storage map and avoid making deep copies each time.
// Note, that if storage map has not been initialized yet - i.e. if it's nil - then it will
// be initialized to an empty map and then returned – so you never receive nil map when
// acquiring. The purpose of this map is to simplify handling user-defined state during the
// lifetime of connection. Try to keep this map reasonably small.
// This API is EXPERIMENTAL and may be changed/removed.
func (c *Client) AcquireStorage() (map[string]any, func(map[string]any)) {
	c.storageMu.Lock()
	if c.storage == nil {
		c.storage = map[string]any{}
	}
	return c.storage, func(updatedStorage map[string]any) {
		c.storage = updatedStorage
		c.storageMu.Unlock()
	}
}

// OnStateSnapshot allows settings StateSnapshotHandler.
// This API is EXPERIMENTAL and may be changed/removed.
func (c *Client) OnStateSnapshot(h StateSnapshotHandler) {
	c.eventHub.stateSnapshotHandler = h
}

// StateSnapshot allows collecting current state copy.
// Mostly useful for connection introspection from the outside.
// This API is EXPERIMENTAL and may be changed/removed.
func (c *Client) StateSnapshot() (any, error) {
	if c.eventHub.stateSnapshotHandler != nil {
		return c.eventHub.stateSnapshotHandler()
	}
	return nil, nil
}

func (c *Client) writeQueueItems(items []queue.Item) error {
	disconnect := c.messageWriter.enqueueMany(items...)
	if disconnect != nil {
		// close in goroutine to not block message broadcast.
		c.spawnCloseUnlessClosing(*disconnect)
		return io.EOF
	}
	return nil
}

// ChannelBatchConfig allows configuring how to write push messages to a channel
// during broadcasts (applied for publication, join and leave pushes).
// This API is EXPERIMENTAL and may be changed/removed.
// If MaxSize is set to 0 then no batching by size will be performed.
// If MaxDelay is set to 0 then no batching by time will be performed.
// If both MaxSize and MaxDelay are set to 0 then no batching will be performed.
type ChannelBatchConfig struct {
	// MaxSize is the maximum number of messages to batch before flushing.
	MaxSize int64
	// MaxDelay is the maximum time to wait before flushing.
	MaxDelay time.Duration
	// FlushLatestPublication if true, then Centrifuge flushes only the latest publication
	// in the batch upon reaching the MaxSize or MaxDelay. Skipping on this level does
	// not work with delta compression.
	FlushLatestPublication bool
}

// channelWriter buffers queue.Item objects of one channel for one connection
// and flushes them after a delay or when a specific batch size is reached.
type channelWriter struct {
	mu        sync.Mutex
	channel   string
	buffer    []queue.Item
	window    *batchWindow
	flushFn   func([]queue.Item) error
	closed    bool
	batchSize int64
	bytes     int64
	budget    *channelBatchBudget

	// latest stores the newest publication position for each key. Older
	// positions retain their key until the buffer is compacted.
	latest   map[string]int
	replaced int
}

func newChannelWriter(flushFn func([]queue.Item) error) *channelWriter {
	return &channelWriter{flushFn: flushFn}
}

func (w *channelWriter) close(flushRemaining bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.window != nil {
		w.window.remove(w)
		w.window = nil
	}
	if flushRemaining {
		w.flushLocked()
	} else {
		w.releaseBytes()
	}
	w.buffer = nil
	w.latest = nil
}

func (w *channelWriter) flushWindow(window *batchWindow) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.window == window {
		w.window = nil
		w.flushLocked()
	}
}

func (w *channelWriter) Add(item queue.Item, config ChannelBatchConfig) *Disconnect {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	coalesce := config.FlushLatestPublication && item.FrameType == protocol.FrameTypePushPublication
	previous, found := w.latest[item.Key]
	size := int64(len(item.Data))
	if coalesce && found {
		size -= int64(len(w.buffer[previous].Data))
	}
	if !w.reserveBytes(size) {
		return &DisconnectSlow
	}

	if coalesce && found && previous == len(w.buffer)-1 {
		w.buffer[previous] = item
	} else {
		if coalesce {
			if w.latest == nil {
				w.latest = make(map[string]int)
			}
			w.latest[item.Key] = len(w.buffer)
			if found {
				w.buffer[previous].Data = nil
				w.replaced++
			}
		}
		w.buffer = append(w.buffer, item)
	}
	w.batchSize++
	// Bound skipped slots even when only the time trigger is enabled.
	if w.replaced > 0 && w.replaced >= len(w.buffer)-w.replaced {
		w.compactLocked()
	}
	if config.MaxSize > 0 && w.batchSize >= config.MaxSize {
		w.flushLocked()
		return nil
	}

	// A size flush leaves the writer in the open window. Subsequent
	// arrivals are flushed at the end of that window.
	if config.MaxDelay > 0 && w.window == nil {
		w.window = channelBatchWindows.join(w.channel, config.MaxDelay, w)
	}
	return nil
}

func (w *channelWriter) reserveBytes(size int64) bool {
	if size == 0 {
		return true
	}
	if w.budget != nil {
		for {
			current := w.budget.bytes.Load()
			if size > w.budget.limit-current {
				return false
			}
			if w.budget.bytes.CompareAndSwap(current, current+size) {
				break
			}
		}
	}
	w.bytes += size
	return true
}

func (w *channelWriter) releaseBytes() {
	if w.budget != nil {
		w.budget.bytes.Add(-w.bytes)
	}
	w.bytes = 0
}

// compactLocked preserves arrival order for the retained publications and
// join and leave pushes.
func (w *channelWriter) compactLocked() {
	dst := 0
	for i, item := range w.buffer {
		if item.FrameType == protocol.FrameTypePushPublication {
			if latest, ok := w.latest[item.Key]; ok {
				if latest != i {
					continue
				}
				w.latest[item.Key] = dst
			}
		}
		w.buffer[dst] = item
		dst++
	}
	clear(w.buffer[dst:])
	w.buffer = w.buffer[:dst]
	w.replaced = 0
}

func (w *channelWriter) flushLocked() {
	if len(w.buffer) == 0 {
		return
	}
	if w.replaced > 0 {
		w.compactLocked()
	}
	_ = w.flushFn(w.buffer)
	w.releaseBytes()
	// Keep small batches warm without retaining a burst's capacity for the
	// lifetime of the subscription.
	if cap(w.buffer) > 256 {
		w.buffer = nil
		w.latest = nil
	} else {
		clear(w.buffer)
		w.buffer = w.buffer[:0]
		clear(w.latest)
	}
	w.batchSize = 0
}

// channelBatchBudget bounds pending channel batches across a connection.
// The connection writer separately checks the queue when a batch is flushed.
type channelBatchBudget struct {
	bytes atomic.Int64
	limit int64
}

type perChannelWriter struct {
	mu      sync.RWMutex
	writers map[string]*channelWriter
	flushFn func([]queue.Item) error
	budget  *channelBatchBudget
	closed  bool
}

func newPerChannelWriter(flushFn func([]queue.Item) error, maxBytes int) *perChannelWriter {
	w := &perChannelWriter{
		writers: make(map[string]*channelWriter),
		flushFn: flushFn,
	}
	if maxBytes > 0 {
		w.budget = &channelBatchBudget{limit: int64(maxBytes)}
	}
	return w
}

func (pcw *perChannelWriter) Close(flushRemaining bool) {
	pcw.mu.Lock()
	defer pcw.mu.Unlock()
	pcw.closed = true
	for _, w := range pcw.writers {
		w.close(flushRemaining)
	}
	pcw.writers = nil
}

func (pcw *perChannelWriter) delWriter(channel string, flushRemaining bool) {
	pcw.mu.Lock()
	defer pcw.mu.Unlock()
	if w := pcw.writers[channel]; w != nil {
		w.close(flushRemaining)
		delete(pcw.writers, channel)
	}
}

func (pcw *perChannelWriter) Add(item queue.Item, ch string, config ChannelBatchConfig) *Disconnect {
	w := pcw.getWriter(ch)
	if w == nil {
		return nil
	}
	return w.Add(item, config)
}

func (pcw *perChannelWriter) getWriter(ch string) *channelWriter {
	pcw.mu.RLock()
	w := pcw.writers[ch]
	closed := pcw.closed
	pcw.mu.RUnlock()
	if w != nil || closed {
		return w
	}

	pcw.mu.Lock()
	defer pcw.mu.Unlock()
	if pcw.closed {
		return nil
	}
	w = pcw.writers[ch]
	if w == nil {
		w = newChannelWriter(pcw.flushFn)
		w.channel = ch
		w.budget = pcw.budget
		pcw.writers[ch] = w
	}
	return w
}

// batchWindows holds the open batch windows of channels. Writers of all
// connections for one channel and delay share a timer. The windows are
// shared by all nodes in the process.
type batchWindows struct {
	shards [batchWindowShards]batchWindowShard
}

const batchWindowShards = 64

type batchWindowShard struct {
	mu      sync.Mutex
	windows map[batchWindowKey]*batchWindow
}

type batchWindowKey struct {
	channel string
	delay   time.Duration
}

type batchWindow struct {
	key     batchWindowKey
	shard   *batchWindowShard
	timer   *time.Timer
	writers map[*channelWriter]struct{}
}

var channelBatchWindows = &batchWindows{}

func (b *batchWindows) join(channel string, delay time.Duration, writer *channelWriter) *batchWindow {
	key := batchWindowKey{channel: channel, delay: delay}
	shard := &b.shards[index(channel, batchWindowShards)]
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if shard.windows == nil {
		shard.windows = make(map[batchWindowKey]*batchWindow)
	}
	window := shard.windows[key]
	if window == nil {
		window = &batchWindow{key: key, shard: shard, writers: make(map[*channelWriter]struct{})}
		shard.windows[key] = window
		window.timer = time.AfterFunc(delay, window.flush)
	}
	window.writers[writer] = struct{}{}
	return window
}

func (w *batchWindow) remove(writer *channelWriter) {
	w.shard.mu.Lock()
	defer w.shard.mu.Unlock()
	delete(w.writers, writer)
	if len(w.writers) == 0 && w.shard.windows[w.key] == w {
		delete(w.shard.windows, w.key)
		w.timer.Stop()
	}
}

// A writer can enter a window while holding its own lock. Release the shard
// lock before acquiring any writer locks.
func (w *batchWindow) flush() {
	w.shard.mu.Lock()
	if w.shard.windows[w.key] != w {
		w.shard.mu.Unlock()
		return
	}
	delete(w.shard.windows, w.key)
	writers := w.writers
	w.writers = nil
	w.shard.mu.Unlock()
	for writer := range writers {
		writer.flushWindow(w)
	}
}

// TimerCanceler is the interface returned from ScheduleTimer which allows the task to be cancelled.
// EXPERIMENTAL API.
type TimerCanceler interface {
	// Cancel the timer.
	Cancel()
}

// TimerScheduler is the interface for scheduling timers.
//
// Callbacks may block: some client periodic operations perform network calls
// (subscription refresh via RefreshHandler, and — for schedulers that run
// callbacks on a goroutine shared between connections — anything the
// application does in AliveHandler). An implementation that runs several
// connections' callbacks on one goroutine therefore lets a single slow
// connection delay the others' pings, so it should bound how many callbacks
// share a goroutine.
//
// Centrifuge does not rely on this for presence updates specifically: when a
// TimerScheduler is set it runs the presence tick on its own goroutine, since
// that tick calls into PresenceManager/MapBroker on every subscribed channel.
//
// EXPERIMENTAL API.
type TimerScheduler interface {
	// ScheduleTimer adds a callback for later execution. The TimerCanceler is returned.
	ScheduleTimer(duration time.Duration, callback func()) TimerCanceler
}
