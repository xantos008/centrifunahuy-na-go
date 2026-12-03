// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package sentryreport forwards a bounded projection of server errors to Sentry.
package sentryreport

import (
	"context"
	"encoding/hex"
	"math/rand/v2"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/xantos008/centrifunahuy-na-go/internal/build"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type observation struct {
	location string
	level    sentry.Level
	at       time.Time
}

// The sync transport runs on one worker. This keeps SDK serialization, receiver
// throttling and HTTP I/O off logging goroutines.
type eventSink interface {
	SendEventWithContext(context.Context, *sentry.Event)
}

const queueSize = 64

type Reporter struct {
	mu     sync.RWMutex
	closed bool
	queue  chan observation
	done   chan struct{}
	cancel context.CancelFunc
	rate   float64
}

// New uses an explicit project DSN. It never consults SENTRY_DSN or installs
// process-wide SDK integrations which could collect request or host details.
func New(cfg configtypes.Sentry) (*Reporter, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if !cfg.Enabled || cfg.SampleRate == 0 {
		return nil, nil
	}
	client := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	sink := sentry.NewHTTPSyncTransport()
	sink.Configure(sentry.ClientOptions{Dsn: cfg.DSN, HTTPClient: client})
	return start(cfg, sink), nil
}

func start(cfg configtypes.Sentry, sink eventSink) *Reporter {
	ctx, cancel := context.WithCancel(context.Background())
	r := &Reporter{queue: make(chan observation, queueSize), done: make(chan struct{}), cancel: cancel, rate: cfg.SampleRate}
	go func() {
		defer close(r.done)
		for o := range r.queue {
			if ctx.Err() != nil {
				return
			}
			id, err := uuid.NewRandom()
			if err != nil {
				continue
			}
			sink.SendEventWithContext(ctx, &sentry.Event{
				EventID: sentry.EventID(hex.EncodeToString(id[:])), Timestamp: o.at, Level: o.level, Platform: "go",
				Environment: cfg.Environment, Release: build.Version, Logger: "cedrazeka",
				Message: "Server error at " + o.location, Fingerprint: []string{o.location},
				Sdk: sentry.SdkInfo{Name: "sentry.go", Version: sentry.SDKVersion},
			})
		}
	}()
	return r
}

// Write ignores records that have no severity.
func (r *Reporter) Write(p []byte) (int, error) { return len(p), nil }

// WriteLevel uses only severity and the compiled call site. Log messages,
// errors, request fields and context never enter the reporting queue.
func (r *Reporter) WriteLevel(level zerolog.Level, p []byte) (int, error) {
	r.capture(level)
	return len(p), nil
}

func (r *Reporter) capture(level zerolog.Level) {
	if level < zerolog.ErrorLevel || level > zerolog.PanicLevel || (r.rate < 1 && rand.Float64() >= r.rate) { //nolint:gosec // Statistical event sampling.
		return
	}
	severity := sentry.LevelError
	if level >= zerolog.FatalLevel {
		severity = sentry.LevelFatal
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed || len(r.queue) == cap(r.queue) {
		return
	}
	o := observation{at: time.Now().UTC(), location: sourceLocation(), level: severity}
	select {
	case r.queue <- o:
	default:
	}
}

func sourceLocation() string {
	const module = "github.com/xantos008/centrifunahuy-na-go/"
	var pcs [24]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		f, more := frames.Next()
		name, own := strings.CutPrefix(f.Function, module)
		if own && !strings.HasPrefix(name, "internal/sentryreport.") {
			return name + ":" + strconv.Itoa(f.Line)
		}
		if !more {
			return "server"
		}
	}
}

// Shutdown seals admissions, drains the queue and cancels in-flight HTTP if
// the application shutdown budget expires.
func (r *Reporter) Shutdown(ctx context.Context) error {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		close(r.queue)
	}
	r.mu.Unlock()
	defer r.cancel()
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		r.cancel()
		<-r.done
		return ctx.Err()
	}
}
