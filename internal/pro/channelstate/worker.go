// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
package channelstate

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	randv2 "math/rand/v2"
	"strconv"
	"sync"
	"time"

	"github.com/redis/rueidis"
	"github.com/rs/zerolog/log"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

//go:embed batch.lua
var batchSource string

//go:embed finish.lua
var finishSource string

var (
	claimBatch  = rueidis.NewLuaScriptNoSha(batchSource)
	finishBatch = rueidis.NewLuaScriptNoSha(finishSource)
	renewLease  = rueidis.NewLuaScriptNoSha("if redis.call('GET',KEYS[1]) == ARGV[1] then return redis.call('PEXPIRE',KEYS[1],ARGV[2]) else return 0 end")
)

const leaseTime = 15 * time.Second

func (m *Manager) Run(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	defer cancel()
	var wg sync.WaitGroup
	lanes := min(len(m.parts), 8)
	for i := range lanes {
		wg.Go(func() { m.poll(ctx, i, lanes) })
	}
	wg.Wait()
	return nil
}

func (m *Manager) poll(ctx context.Context, first, stride int) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var nextLog time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		wait := 500 * time.Millisecond
		for i := first; i < len(m.parts) && ctx.Err() == nil; i += stride {
			n, err := m.process(ctx, m.parts[i])
			if err != nil && ctx.Err() == nil && time.Now().After(nextLog) {
				log.Warn().Int("partition", i).Msg("channel state delivery deferred")
				nextLog = time.Now().Add(10 * time.Second)
			}
			if err == nil && n == batchSize {
				wait = 0
			}
		}
		timer.Reset(wait)
	}
}

func (m *Manager) process(ctx context.Context, p partition) (int, error) {
	lease := rand.Text()
	keys := []string{p.key + "due", p.key + "events", p.key + "lease", p.key + "retry"}
	leaseMS := strconv.FormatInt(leaseTime.Milliseconds(), 10)
	reply := p.exec(ctx, claimBatch, keys, []string{lease, leaseMS, strconv.Itoa(batchSize), strconv.Itoa(queueLimit)})
	lag, rows, err := parseClaim(reply)
	if observe := m.opts.ObserveQueueLag; observe != nil {
		observe(p.index, lag, err == nil)
	}
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	events := make([]*proxyproto.ChannelEvent, 0, len(rows))
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ms, err := strconv.ParseInt(row.FieldValues["ms"], 10, 64)
		if err != nil {
			return 0, errors.New("invalid timestamp in channel state event")
		}
		events = append(events, &proxyproto.ChannelEvent{Channel: row.FieldValues["channel"], Type: row.FieldValues["type"], TimeMs: ms})
		ids = append(ids, row.ID)
	}
	notifyCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(leaseTime / 3)
		defer ticker.Stop()
		for {
			select {
			case <-notifyCtx.Done():
				return
			case <-ticker.C:
				ok, err := p.exec(notifyCtx, renewLease, []string{keys[2]}, []string{lease, leaseMS}).ToInt64()
				if err != nil || ok != 1 {
					cancel()
					return
				}
			}
		}
	}()
	notifyErr := m.opts.Notify(notifyCtx, events)
	cancel()
	<-done
	status := "ok"
	if notifyErr != nil {
		status = "retry"
	}
	jitter := 500 + randv2.IntN(501) //nolint:gosec // Backoff jitter only. The lease token uses crypto/rand.
	args := append([]string{lease, status, strconv.Itoa(jitter)}, ids...)
	err = p.exec(ctx, finishBatch, []string{keys[1], keys[2], keys[3], p.key + "failures"}, args).Error()
	return len(rows), errors.Join(notifyErr, err)
}

func parseClaim(reply rueidis.RedisResult) (int64, []rueidis.XRangeEntry, error) {
	parts, err := reply.ToArray()
	if err != nil {
		return 0, nil, err
	}
	if len(parts) != 2 {
		return 0, nil, errors.New("invalid channel state claim")
	}
	lag, err := parts[0].ToInt64()
	if err != nil || lag < 0 {
		return 0, nil, errors.New("invalid channel state queue lag")
	}
	rows, err := parts[1].AsXRange()
	return lag, rows, err
}
