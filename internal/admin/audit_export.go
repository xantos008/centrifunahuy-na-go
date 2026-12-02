// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/xantos008/centrifunahuy-na-go/internal/adminaudit"
)

var errInvalidAuditQuery = errors.New("invalid audit export query")

func auditFilter(query string) (adminaudit.Filter, bool, error) {
	f := adminaudit.Filter{Limit: adminaudit.DefaultLimit}
	if len(query) > 8192 {
		return f, false, errInvalidAuditQuery
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return f, false, errInvalidAuditQuery
	}
	for key, v := range values {
		if len(v) != 1 || v[0] == "" {
			return f, false, errInvalidAuditQuery
		}
		switch key {
		case "limit":
			n, err := strconv.Atoi(v[0])
			if err != nil || n < 1 || n > adminaudit.MaxLimit {
				return f, false, errInvalidAuditQuery
			}
			f.Limit = n
		case "after", "through":
			id, err := strconv.ParseInt(v[0], 10, 64)
			if err != nil || id < 0 {
				return f, false, errInvalidAuditQuery
			}
			if key == "after" {
				f.After = id
			} else {
				f.Through = id
			}
		case "actor":
			f.Actor = v[0]
			if auditIdentifier(f.Actor, 1024) != f.Actor {
				return f, false, errInvalidAuditQuery
			}
		case "action":
			f.Action = v[0]
			if auditIdentifier(f.Action, 128) != f.Action {
				return f, false, errInvalidAuditQuery
			}
		default:
			return f, false, errInvalidAuditQuery
		}
	}
	return f, values.Has("through"), nil
}

func (h *Handler) exportAudit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := h.authenticate(r)
	a := h.audit.start(w, r)
	result := "error"
	defer func() { a.record(r, id, "audit.export", result) }()
	if id.role != roleAdmin {
		result = "denied"
		if id.role == roleAnonymous {
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.WriteHeader(http.StatusForbidden)
		}
		return
	}
	filter, hasThrough, err := auditFilter(r.URL.RawQuery)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !hasThrough {
		filter.Through, err = h.audit.store.LastID(r.Context())
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	rows, err := h.audit.store.List(r.Context(), filter)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if rows == nil {
		rows = []adminaudit.Row{}
	}
	var next int64
	if len(rows) == filter.Limit && rows[len(rows)-1].ID < filter.Through {
		next = rows[len(rows)-1].ID
	}
	w.Header().Set("Content-Type", "application/json")
	if json.NewEncoder(w).Encode(struct {
		Events    []adminaudit.Row `json:"events"`
		Through   int64            `json:"through"`
		NextAfter int64            `json:"next_after,omitempty"`
	}{rows, filter.Through, next}) == nil {
		result = "ok"
	}
}
