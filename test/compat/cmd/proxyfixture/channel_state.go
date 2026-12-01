// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	p "github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

type channelStateAttempt struct {
	Type   string `json:"type"`
	TimeMS int64  `json:"time_ms"`
	Failed bool   `json:"failed"`
}

type channelStateEvents struct {
	mu       sync.Mutex
	attempts map[string][]channelStateAttempt
	changed  chan struct{}
}

func newChannelStateEvents() *channelStateEvents {
	return &channelStateEvents{
		attempts: make(map[string][]channelStateAttempt),
		changed:  make(chan struct{}),
	}
}

func (f fixture) NotifyChannelState(_ context.Context, req *p.NotifyChannelStateRequest) (*p.NotifyChannelStateResponse, error) {
	events := f.stateEvents
	events.mu.Lock()
	defer events.mu.Unlock()
	failed := false
	for _, event := range req.GetEvents() {
		if !strings.HasPrefix(event.GetChannel(), "stateprobe:") {
			return &p.NotifyChannelStateResponse{Error: denied()}, nil
		}
		if event.GetType() == "vacated" {
			alreadyAttempted := false
			for _, prior := range events.attempts[event.Channel] {
				if prior.Type == "vacated" {
					alreadyAttempted = true
					break
				}
			}
			failed = failed || !alreadyAttempted
		}
	}
	for _, event := range req.GetEvents() {
		events.attempts[event.Channel] = append(events.attempts[event.Channel], channelStateAttempt{
			Type: event.Type, TimeMS: event.TimeMs, Failed: failed,
		})
	}
	close(events.changed)
	events.changed = make(chan struct{})
	if failed {
		return &p.NotifyChannelStateResponse{Error: denied()}, nil
	}
	return &p.NotifyChannelStateResponse{Result: &p.NotifyChannelStateResult{}}, nil
}

// observe waits for an attempt after a known count or until the test's
// bounded quiet period expires. The fixture stays on the private network.
func (e *channelStateEvents) observe(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	channel := query.Get("channel")
	after, afterErr := strconv.Atoi(query.Get("after"))
	wait, waitErr := strconv.Atoi(query.Get("wait_ms"))
	if !strings.HasPrefix(channel, "stateprobe:") || afterErr != nil || after < 0 ||
		waitErr != nil || wait < 0 || wait > 8000 {
		http.Error(w, "invalid state observation", http.StatusBadRequest)
		return
	}
	timer := time.NewTimer(time.Duration(wait) * time.Millisecond)
	defer timer.Stop()
	for {
		e.mu.Lock()
		if len(e.attempts[channel]) > after || wait == 0 {
			response := struct {
				NowMS    int64                 `json:"now_ms"`
				Attempts []channelStateAttempt `json:"attempts"`
			}{time.Now().UnixMilli(), e.attempts[channel]}
			// Existing entries are immutable after being appended.
			e.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(response); err != nil {
				log.Print(err)
			}
			return
		}
		changed := e.changed
		e.mu.Unlock()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
			wait = 0
		case <-changed:
		}
	}
}
