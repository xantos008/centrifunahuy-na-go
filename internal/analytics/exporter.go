// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

// Sink accepts a homogeneous batch. It must honor context cancellation.
// A failed write can have reached the backend before its acknowledgement was lost.
type Sink interface {
	WriteBatch(context.Context, []Row) error
}

// Exporter owns one independent FIFO and writer per enabled export.
type Exporter struct {
	queues  map[string]*exportQueue
	metrics *Metrics
	closing chan struct{}
	done    chan struct{}
	seal    sync.Once
	cancel  context.CancelFunc
}

type exportQueue struct {
	mu        sync.Mutex
	closed    bool
	discarded bool
	// outstanding includes the worker's in-flight batch until acknowledged.
	outstanding int
	capacity    int
	first, last *rowBlock
}

// Grow on demand. Admission never copies the backlog or waits for ClickHouse.
type rowBlock struct {
	next       *rowBlock
	start, end int
	rows       [128]Row
}

func NewExporter(exports configtypes.AnalyticsExports, sink Sink, metrics *Metrics) *Exporter {
	ctx, cancel := context.WithCancel(context.Background())
	e := &Exporter{queues: make(map[string]*exportQueue), metrics: metrics, closing: make(chan struct{}), done: make(chan struct{}), cancel: cancel}
	var workers sync.WaitGroup
	for _, kind := range exports.EnabledKinds() {
		opts, _ := exports.Options(kind)
		q := &exportQueue{capacity: opts.MaxBufferSize}
		e.queues[kind] = q
		workers.Go(func() { e.run(ctx, kind, q, opts, sink) })
	}
	go func() { workers.Wait(); close(e.done) }()
	return e
}

// Enqueue returns true if the projected row was admitted. A full export drops
// the newest row; other export kinds have independent budgets.
func (e *Exporter) Enqueue(row Row) bool {
	if !isProjectedRow(row) {
		return false
	}
	kind := row.Kind()
	q := e.queues[kind]
	if q == nil {
		return false
	}
	if !q.offer(row) {
		e.metrics.drop(kind, 1)
		return false
	}
	return true
}

func (q *exportQueue) offer(row Row) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.outstanding >= q.capacity {
		return false
	}
	if q.last == nil || q.last.end == len(q.last.rows) {
		block := new(rowBlock)
		if q.last == nil {
			q.first = block
		} else {
			q.last.next = block
		}
		q.last = block
	}
	q.last.rows[q.last.end] = row
	q.last.end++
	q.outstanding++
	return true
}

func (q *exportQueue) takeBatch(limit int) []Row {
	q.mu.Lock()
	n := min(limit, q.outstanding)
	q.mu.Unlock()
	if n == 0 {
		return nil
	}
	batch := make([]Row, 0, n)
	for len(batch) < n {
		q.mu.Lock()
		head := q.first
		if head == nil {
			q.mu.Unlock()
			break
		} // Deadline discarded the queue.
		end := min(head.end, head.start+n-len(batch))
		batch = append(batch, head.rows[head.start:end]...)
		clear(head.rows[head.start:end])
		head.start = end
		if head.start == head.end {
			q.first = head.next
			if q.first == nil {
				q.last = nil
			}
		}
		q.mu.Unlock()
	}
	return batch
}

// settle and discard serialize acknowledgement against deadline expiry.
func (q *exportQueue) settle(n int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.discarded {
		q.outstanding -= n
	}
}

func (q *exportQueue) discard() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := q.outstanding
	q.outstanding = 0
	q.first, q.last = nil, nil
	q.discarded = true
	return n
}

func (e *Exporter) run(ctx context.Context, kind string, q *exportQueue, opts configtypes.AnalyticsExportOptions, sink Sink) {
	interval := opts.FlushInterval.ToDuration()
	timer := time.NewTimer(interval)
	defer timer.Stop()
	var batch []Row
	draining := false
	for {
		if !draining {
			select {
			case <-ctx.Done():
				return
			case <-e.closing:
				draining = true
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			return
		}
		if len(batch) == 0 {
			batch = q.takeBatch(opts.FlushSize)
		}
		if len(batch) > 0 {
			start := time.Now()
			attempts := 1
			err := sink.WriteBatch(ctx, batch)
			if err != nil && ctx.Err() == nil {
				attempts++
				err = sink.WriteBatch(ctx, batch)
			}
			if err == nil {
				q.settle(len(batch))
			}
			e.metrics.flush(kind, len(batch), attempts, time.Since(start), err == nil)
			if err == nil {
				batch = nil
			} else if draining {
				// Give the server time to recover without spinning on a broken
				// connection, even if the configured periodic interval is hours.
				timer.Reset(min(interval, 250*time.Millisecond))
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
				}
			}
		} else if draining {
			return
		}

		if !draining {
			timer.Reset(interval)
		}
	}
}

// Shutdown seals admissions and drains all queues concurrently. At expiry
// every unacknowledged row is counted and the writer contexts are cancelled.
func (e *Exporter) Shutdown(ctx context.Context) error {
	e.seal.Do(func() {
		for _, q := range e.queues {
			q.mu.Lock()
			q.closed = true
			q.mu.Unlock()
		}
		close(e.closing)
	})
	select {
	case <-e.done:
		e.cancel()
		return nil
	case <-ctx.Done():
		var drops []string
		for kind, q := range e.queues {
			if n := q.discard(); n > 0 {
				e.metrics.drop(kind, n)
				drops = append(drops, fmt.Sprintf("%s=%d", kind, n))
			}
		}
		e.cancel()
		if len(drops) > 0 {
			sort.Strings(drops)
			return fmt.Errorf("unacknowledged ClickHouse rows dropped (%s): %w", strings.Join(drops, ", "), ctx.Err())
		}
		return ctx.Err()
	}
}
