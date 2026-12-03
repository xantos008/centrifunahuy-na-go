// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type batchWriterFunc func(context.Context, []Row) error

func (f batchWriterFunc) WriteBatch(ctx context.Context, rows []Row) error { return f(ctx, rows) }

func testPubRow(id string) Row { return publicationRow{event: PublicationEvent{UID: id}} }

func TestExporterRetainsFailedBatch(t *testing.T) {
	exports := configtypes.AnalyticsExports{}
	exports.Publications.AnalyticsExportOptions = configtypes.AnalyticsExportOptions{Enabled: true, MaxBufferSize: 3, FlushSize: 2, FlushInterval: configtypes.Duration(20 * time.Millisecond)}
	metrics, err := NewMetrics(prometheus.NewRegistry(), false)
	require.NoError(t, err)
	type attempt struct {
		ids    []string
		result chan error
	}
	attempts := make(chan attempt)
	sink := batchWriterFunc(func(ctx context.Context, rows []Row) error {
		a := attempt{result: make(chan error, 1)}
		for _, row := range rows {
			a.ids = append(a.ids, row.(publicationRow).event.UID)
		}
		select {
		case attempts <- a:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case err := <-a.result:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	e := NewExporter(exports, sink, metrics)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = e.Shutdown(ctx)
	})
	for _, id := range []string{"a", "b", "c"} {
		require.True(t, e.Enqueue(testPubRow(id)))
	}
	next := func() attempt {
		t.Helper()
		select {
		case a := <-attempts:
			return a
		case <-time.After(2 * time.Second):
			t.Fatal("missing write attempt")
			return attempt{}
		}
	}
	for i := 0; i < 3; i++ {
		a := next()
		require.Equal(t, []string{"a", "b"}, a.ids)
		// In-flight and retrying rows still occupy their original capacity.
		require.False(t, e.Enqueue(testPubRow("overflow")))
		if i < 2 {
			a.result <- errors.New("receiver unavailable")
		} else {
			a.result <- nil
		}
	}
	a := next()
	require.Equal(t, []string{"c"}, a.ids)
	a.result <- nil
	require.NoError(t, e.Shutdown(t.Context()))
	require.Equal(t, float64(3), testutil.ToFloat64(metrics.dropped.WithLabelValues("publications")))
}

func TestExporterIndependentWorkersAndDeadline(t *testing.T) {
	reg := prometheus.NewRegistry()
	metrics, err := NewMetrics(reg, false)
	require.NoError(t, err)
	exports := configtypes.AnalyticsExports{}
	exports.Notifications = configtypes.AnalyticsExportOptions{Enabled: true, FlushInterval: configtypes.Duration(time.Hour)}
	exports.Publications.AnalyticsExportOptions = configtypes.AnalyticsExportOptions{Enabled: true, FlushSize: 1, FlushInterval: configtypes.Duration(time.Hour)}
	var sent atomic.Int64
	started := make(chan struct{})
	e := NewExporter(exports, batchWriterFunc(func(ctx context.Context, b []Row) error {
		if b[0].Kind() == "publications" {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		sent.Add(int64(len(b)))
		return nil
	}), metrics)
	require.False(t, e.Enqueue(nil))
	require.False(t, e.Enqueue(subscriptionRow{}))
	require.True(t, e.Enqueue(testPubRow("a")))
	require.True(t, e.Enqueue(testPubRow("b")))
	require.True(t, e.Enqueue(notificationRow{}))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, e.Shutdown(ctx), context.DeadlineExceeded)
	select {
	case <-started:
	default:
		t.Fatal("shutdown deadline expired before the writer started")
	}
	require.EqualValues(t, 1, sent.Load())
	require.EqualValues(t, 2, testutil.ToFloat64(metrics.dropped.WithLabelValues("publications")))
	select {
	case <-e.done:
	case <-time.After(time.Second):
		t.Fatal("cancelled worker did not exit")
	}
}

func TestExporterDrainAcrossBlocks(t *testing.T) {
	exports := configtypes.AnalyticsExports{}
	exports.Notifications = configtypes.AnalyticsExportOptions{Enabled: true, MaxBufferSize: 500, FlushInterval: configtypes.Duration(time.Hour), FlushSize: 107}
	var batchSizes []int
	e := NewExporter(exports, batchWriterFunc(func(_ context.Context, b []Row) error { batchSizes = append(batchSizes, len(b)); return nil }), nil)
	var accepted atomic.Int64
	var producers sync.WaitGroup
	for range 8 {
		producers.Go(func() {
			for range 128 {
				if e.Enqueue(notificationRow{}) {
					accepted.Add(1)
				}
			}
		})
	}
	producers.Wait()
	require.EqualValues(t, 500, accepted.Load())
	require.NoError(t, e.Shutdown(t.Context()))
	require.Equal(t, []int{107, 107, 107, 107, 72}, batchSizes)
	require.False(t, e.Enqueue(notificationRow{}))
	require.NoError(t, e.Shutdown(t.Context()))
}
