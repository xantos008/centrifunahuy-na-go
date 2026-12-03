// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package sentryreport

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type blockedSink struct {
	entered chan struct{}
	release chan struct{}
	sent    atomic.Int64
}

func (s *blockedSink) SendEventWithContext(ctx context.Context, _ *sentry.Event) {
	if s.sent.Add(1) == 1 {
		close(s.entered)
	}
	select {
	case <-ctx.Done():
	case <-s.release:
	}
}

func TestBoundedQueueAndShutdown(t *testing.T) {
	sink := &blockedSink{entered: make(chan struct{}), release: make(chan struct{})}
	r := start(configtypes.Sentry{SampleRate: 1}, sink)
	r.capture(zerolog.ErrorLevel)
	select {
	case <-sink.entered:
	case <-time.After(time.Second):
		t.Fatal("worker never started")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 1024 {
				r.capture(zerolog.FatalLevel)
			}
		})
	}
	wg.Wait()
	require.Len(t, r.queue, queueSize)
	close(sink.release)
	require.NoError(t, r.Shutdown(t.Context()))
	require.EqualValues(t, queueSize+1, sink.sent.Load())
	r.capture(zerolog.ErrorLevel)
	require.NoError(t, r.Shutdown(t.Context()))
}

func BenchmarkErrorLog(b *testing.B) {
	r := &Reporter{queue: make(chan observation, 1), rate: 1}
	r.queue <- observation{}
	for _, tc := range []struct {
		name string
		out  io.Writer
	}{
		{"disabled", io.Discard},
		{"saturated", zerolog.MultiLevelWriter(r, io.Discard)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			logger := zerolog.New(tc.out)
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					logger.Error().Msg("benchmark")
				}
			})
		})
	}
}
