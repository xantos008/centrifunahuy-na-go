// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/centrifugal/centrifuge"
)

const (
	clientTimerTick   = 10 * time.Millisecond
	clientTimerSlots  = 4096
	clientTimerShards = 4
)

// Each shard dispatches due timers in batches. The library offloads callbacks
// that perform network I/O, so a slow presence store or refresh proxy does not
// hold up a shard's pings.
type clientTimerScheduler struct {
	shards   [clientTimerShards]clientTimerShard
	next     atomic.Uint64
	done     chan struct{}
	stopOnce sync.Once
	workers  sync.WaitGroup
}

type clientTimerShard struct {
	mu      sync.Mutex
	start   time.Time
	buckets [clientTimerSlots]*clientTimer
	tick    int64
	stopped bool
}

type clientTimer struct {
	shard      *clientTimerShard
	callback   func()
	tick       int64
	prev, next *clientTimer
	queued     bool
	canceled   atomic.Bool
}

func newClientTimerScheduler() *clientTimerScheduler {
	s := &clientTimerScheduler{done: make(chan struct{})}
	for i := range s.shards {
		shard := &s.shards[i]
		shard.start = time.Now()
		s.workers.Go(func() { shard.run(s.done) })
	}
	return s
}

func (s *clientTimerScheduler) ScheduleTimer(delay time.Duration, callback func()) centrifuge.TimerCanceler {
	deadline := time.Now().Add(max(delay, 0))
	shard := &s.shards[(s.next.Add(1)-1)%clientTimerShards]
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if shard.stopped {
		return stoppedClientTimer{}
	}
	elapsed := deadline.Sub(shard.start)
	tick := elapsed / clientTimerTick
	if elapsed%clientTimerTick != 0 {
		tick++
	}
	nextTick := max(shard.tick+1, int64(tick))
	bucket := &shard.buckets[nextTick%clientTimerSlots]
	timer := &clientTimer{shard: shard, tick: nextTick, callback: callback, queued: true, next: *bucket}
	if *bucket != nil {
		(*bucket).prev = timer
	}
	*bucket = timer
	return timer
}

func (s *clientTimerScheduler) stop() {
	s.stopOnce.Do(func() {
		for i := range s.shards {
			shard := &s.shards[i]
			shard.mu.Lock()
			shard.stopped = true
			for i, head := range shard.buckets {
				for timer := head; timer != nil; {
					next := timer.next
					timer.prev, timer.next = nil, nil
					timer.queued = false
					timer = next
				}
				shard.buckets[i] = nil
			}
			shard.mu.Unlock()
		}
		close(s.done)
	})
	s.workers.Wait()
}

func (s *clientTimerShard) run(done <-chan struct{}) {
	ticker := time.NewTicker(clientTimerTick)
	defer ticker.Stop()
	var due []*clientTimer
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			due = s.takeDue(due[:0])
			for _, timer := range due {
				select {
				case <-done:
					return
				default:
				}
				if !timer.canceled.Load() {
					timer.callback()
				}
			}
			clear(due)
		}
	}
}

func (s *clientTimerShard) takeDue(due []*clientTimer) []*clientTimer {
	now := int64(time.Since(s.start) / clientTimerTick)
	s.mu.Lock()
	defer s.mu.Unlock()
	// After a pause, one revolution covers every bucket. Absolute tick
	// numbers distinguish due timers from future timers in the same slot.
	for tick := max(s.tick+1, now-clientTimerSlots+1); tick <= now; tick++ {
		for timer := s.buckets[tick%clientTimerSlots]; timer != nil; {
			next := timer.next
			if timer.tick <= now {
				timer.remove()
				due = append(due, timer)
			}
			timer = next
		}
	}
	s.tick = now
	return due
}

func (t *clientTimer) Cancel() {
	t.canceled.Store(true)
	s := t.shard
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.queued {
		t.remove()
	}
}

// The shard lock is held by the caller.
func (t *clientTimer) remove() {
	if t.prev != nil {
		t.prev.next = t.next
	} else {
		t.shard.buckets[t.tick%clientTimerSlots] = t.next
	}
	if t.next != nil {
		t.next.prev = t.prev
	}
	t.prev, t.next = nil, nil
	t.queued = false
}

type stoppedClientTimer struct{}

func (stoppedClientTimer) Cancel() {}
