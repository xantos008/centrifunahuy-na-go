// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/admintrace"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
)

const (
	traceBodyLimit    = 32 << 10
	traceWriteTimeout = 5 * time.Second
	traceAuthInterval = 10 * time.Second
	traceAuthTimeout  = 2 * time.Second
	traceMediaType    = "application/x-ndjson"
	traceAction       = "trace.start"
)

type traceRequest struct {
	Type            string `json:"type"`
	Entity          string `json:"entity"`
	Filter          string `json:"filter"`
	Limit           int    `json:"limit"`
	DurationSeconds int    `json:"duration_seconds"`
	SampleEvery     int    `json:"sample_every"`
}

func decodeTraceRequest(body io.Reader) (traceRequest, bool) {
	var req traceRequest
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return req, false
	}
	valid := (req.Type == "user" || req.Type == "channel") && req.Entity != "" &&
		req.Limit >= 0 && req.Limit <= 100_000 &&
		req.DurationSeconds >= 0 && req.DurationSeconds <= 3_600 &&
		req.SampleEvery >= 0 && req.SampleEvery <= 1_000
	if req.SampleEvery == 0 {
		req.SampleEvery = 1
	}
	return req, valid
}

// MountTrace installs the streaming route before the admin handler is served.
func (h *Handler) MountTrace(hub *admintrace.Hub) {
	prefix := strings.TrimRight(h.config.HandlerPrefix, "/")
	h.mux.HandleFunc(prefix+"/admin/trace", func(w http.ResponseWriter, r *http.Request) {
		h.serveTrace(w, r, hub)
	})
}

func (h *Handler) traceIdentity(r *http.Request) identity {
	keys := r.Header.Values("X-API-Key")
	if len(keys) == 0 {
		return h.authenticate(r)
	}
	if len(keys) == 1 && h.config.APIKey != "" && tools.SecureCompareString(keys[0], h.config.APIKey) {
		return identity{role: roleAdmin, actor: "api_key", auth: "api_key"}
	}
	return identity{auth: "api_key"}
}

func (h *Handler) serveTrace(w http.ResponseWriter, r *http.Request, hub *admintrace.Hub) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := h.traceIdentity(r)
	audit := h.audit.start(w, r)
	if !id.authenticated() || id.role != roleAdmin {
		audit.record(r, id, traceAction, "denied")
		if id.role == roleAnonymous {
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.WriteHeader(http.StatusForbidden)
		}
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, traceBodyLimit)
	req, valid := decodeTraceRequest(r.Body)
	if !valid || r.URL.RawQuery != "" {
		audit.record(r, id, traceAction, "error")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	sub, err := hub.Subscribe(req.Type, req.Entity, req.Filter)
	if err != nil {
		audit.record(r, id, traceAction, "error")
		status := http.StatusServiceUnavailable
		switch {
		case errors.Is(err, admintrace.ErrInvalid):
			status = http.StatusBadRequest
		case errors.Is(err, admintrace.ErrCapacity):
			status = http.StatusTooManyRequests
		}
		w.WriteHeader(status)
		return
	}
	defer sub.Close()
	controller := http.NewResponseController(w)
	deadline := time.Now().Add(traceWriteTimeout)
	if err = controller.SetWriteDeadline(deadline); err != nil {
		audit.record(r, id, traceAction, "error")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	// Record authorized access before exposing any trace data. Request filters,
	// target identifiers and streamed events are omitted from this record.
	audit.record(r, id, traceAction, "ok")
	w.Header().Set("Content-Type", traceMediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if !flushTrace(controller, deadline) {
		return
	}
	h.streamTrace(w, r, controller, sub, id, req)
}

func flushTrace(controller *http.ResponseController, deadline time.Time) bool {
	return controller.Flush() == nil && time.Now().Before(deadline) && controller.SetWriteDeadline(time.Time{}) == nil
}

func (h *Handler) streamTrace(w http.ResponseWriter, r *http.Request, controller *http.ResponseController, sub *admintrace.Subscription, id identity, req traceRequest) {
	ctx := r.Context()
	if req.DurationSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.DurationSeconds)*time.Second)
		defer cancel()
	}
	recheck := time.NewTicker(traceAuthInterval)
	defer recheck.Stop()
	encoder := json.NewEncoder(w)
	var count, skipped int
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Done():
			return
		case <-recheck.C:
			verifyCtx, cancel := context.WithTimeout(ctx, traceAuthTimeout)
			fresh := h.traceIdentity(r.WithContext(verifyCtx))
			cancel()
			if !fresh.authenticated() || fresh.role != roleAdmin || fresh.actor != id.actor || fresh.auth != id.auth {
				return
			}
		case event, ok := <-sub.Events:
			if !ok {
				return
			}
			if !sub.Match(event) {
				continue
			}
			if skipped > 0 {
				skipped--
				continue
			}
			skipped = req.SampleEvery - 1
			select {
			case <-ctx.Done():
				return
			case <-sub.Done():
				return
			default:
			}
			deadline := time.Now().Add(traceWriteTimeout)
			if expires, ok := ctx.Deadline(); ok && expires.Before(deadline) {
				deadline = expires
			}
			if controller.SetWriteDeadline(deadline) != nil || encoder.Encode(event) != nil || !flushTrace(controller, deadline) {
				return
			}
			count++
			if req.Limit > 0 && count == req.Limit {
				return
			}
		}
	}
}
