// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
)

const analyticsBodyLimit = 32 << 10

// AnalyticsReader serves bounded admin queries against stored analytics.
type AnalyticsReader interface {
	Query(context.Context, string, analytics.Query) (analytics.Result, error)
}

type analyticsCapabilities struct {
	Exports        []string `json:"exports"`
	FlightRecorder bool     `json:"flight_recorder"`
}

// MountAnalytics reserves the versioned analytics routes before serving admin requests.
func (h *Handler) MountAnalytics(reader AnalyticsReader, exports []string, flightRecorder bool) {
	prefix := strings.TrimRight(h.config.HandlerPrefix, "/") + "/admin/x/v1/analytics/"
	caps := analyticsCapabilities{Exports: append([]string{}, exports...), FlightRecorder: flightRecorder}
	h.mux.HandleFunc(prefix, http.NotFound)
	for _, view := range []string{"capabilities", "trends", "leaderboard", "user", "channel", "connection", "recorder", "export"} {
		h.mux.HandleFunc(prefix+view, func(w http.ResponseWriter, r *http.Request) {
			h.serveAnalytics(w, r, reader, caps, view)
		})
	}
}

func (h *Handler) serveAnalytics(w http.ResponseWriter, r *http.Request, reader AnalyticsReader, caps analyticsCapabilities, view string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	id := h.authenticate(r)
	audit := h.audit.start(w, r)
	result := "error"
	defer func() { audit.record(r, id, "analytics."+view, result) }()

	isExport := view == "export"
	if reader == nil || !caps.FlightRecorder && (view == "recorder" || isExport) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !id.authenticated() || isExport && id.role != roleAdmin {
		result = "denied"
		if id.role == roleAnonymous {
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.WriteHeader(http.StatusForbidden)
		}
		return
	}

	method := http.MethodPost
	if view == "capabilities" {
		method = http.MethodGet
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if view == "capabilities" {
		w.Header().Set("Content-Type", "application/json")
		if json.NewEncoder(w).Encode(caps) == nil {
			result = "ok"
		}
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, analyticsBodyLimit)
	query, err := decodeAnalyticsQuery(r.Body)
	if err != nil {
		var maxBytes *http.MaxBytesError
		if errors.As(err, &maxBytes) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	data, err := reader.Query(r.Context(), view, query)
	if err != nil {
		w.WriteHeader(analyticsErrorStatus(err))
		return
	}
	if isExport {
		result = writeAnalyticsCSV(w, data)
		return
	}

	raw, err := json.Marshal(data)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(raw); err == nil {
		result = analyticsAuditResult(data.Partial, data.Truncated)
	}
}

func decodeAnalyticsQuery(body io.Reader) (analytics.Query, error) {
	var query analytics.Query
	raw, err := io.ReadAll(body)
	if err != nil {
		return query, err
	}
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return query, analytics.ErrInvalidQuery
	}
	err = jsonv2.Unmarshal(raw, &query, jsonv2.RejectUnknownMembers(true))
	return query, err
}

func analyticsErrorStatus(err error) int {
	switch {
	case errors.Is(err, analytics.ErrInvalidQuery):
		return http.StatusBadRequest
	case errors.Is(err, analytics.ErrExportDisabled):
		return http.StatusNotFound
	case errors.Is(err, analytics.ErrQueryBusy):
		return http.StatusTooManyRequests
	default:
		return http.StatusServiceUnavailable
	}
}

func analyticsAuditResult(partial, truncated bool) string {
	if partial || truncated {
		return "partial"
	}
	return "ok"
}
