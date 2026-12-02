// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/google/uuid"
	"github.com/xantos008/centrifunahuy-na-go/internal/adminsnapshot"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/labels"
)

type snapshotReader interface {
	Save(context.Context, adminsnapshot.Meta) error
	Get(context.Context, string) (adminsnapshot.Meta, error)
	List(context.Context, time.Time, string, int) ([]adminsnapshot.Meta, error)
	Rows(context.Context, adminsnapshot.Meta, adminsnapshot.Page) ([]adminsnapshot.Row, error)
}
type clusterInspection interface {
	Gather(context.Context, adminsnapshot.Meta, adminsnapshot.Request) ([]string, []string, error)
	Live(context.Context, adminsnapshot.Request, adminsnapshot.Page) ([]adminsnapshot.Row, []string, []string, error)
}

type inspection struct {
	store   snapshotReader
	cluster clusterInspection
	ttl     time.Duration
}

// MountInspection installs the node-local configuration view and the enabled
// inspection routes before the admin handler is exposed to the listener.
func (h *Handler) MountInspection(current *config.Container, cluster *adminsnapshot.Gatherer, store *adminsnapshot.Storage) error {
	cfg := current.ConfigRef()
	prefix := strings.TrimRight(cfg.Admin.HandlerPrefix, "/")
	if err := h.mountConfigView(prefix, current); err != nil {
		return err
	}
	var s inspection
	s.cluster = cluster
	if cfg.ClickHouseAnalytics.Snapshots.Enabled {
		if store == nil || cluster == nil {
			return errors.New("snapshot service unavailable")
		}
		retention, err := cfg.ClickHouseAnalytics.Snapshots.Retention()
		if err != nil {
			return err
		}
		s.store, s.ttl = store, retention
	}
	if cfg.Connections.Enabled && cluster == nil {
		return errors.New("live inspection unavailable")
	}
	h.mountSnapshotRoutes(prefix, s, cfg.Connections.Enabled)
	return nil
}

func (h *Handler) mountSnapshotRoutes(prefix string, s inspection, live bool) {
	base := prefix + "/admin/x/v1"
	routes := http.NewServeMux()
	route := func(method, path, action string, adminOnly bool, handler func(http.ResponseWriter, *http.Request) int) {
		routes.HandleFunc(method+" "+base+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			id := h.authenticate(r)
			a := h.audit.start(w, r)
			if !id.authenticated() || adminOnly && id.role != roleAdmin {
				a.record(r, id, action, "denied")
				if id.role == roleAnonymous {
					w.WriteHeader(http.StatusUnauthorized)
				} else {
					w.WriteHeader(http.StatusForbidden)
				}
				return
			}
			if r.Method != method {
				w.Header().Set("Allow", method)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			status := handler(w, r)
			if status != 0 {
				a.record(r, id, action, "error")
				if status > 0 {
					w.WriteHeader(status)
				}
				return
			}
			a.record(r, id, action, "ok")
		})
	}
	if s.store != nil {
		h.mux.Handle(base+"/snapshots", routes)
		h.mux.Handle(base+"/snapshots/", routes)
		route("POST", "/snapshots", "snapshot.create", true, s.create)
		route("GET", "/snapshots", "snapshot.list", false, s.list)
		route("GET", "/snapshots/{id}", "snapshot.info", false, s.info)
		route("GET", "/snapshots/{id}/rows", "snapshot.rows", false, s.rows)
		route("GET", "/snapshots/{id}/export", "snapshot.export", true, s.rows)
	}
	if live {
		h.mux.Handle(base+"/connections", routes)
		h.mux.Handle(base+"/connections/", routes)
		route("GET", "/connections", "connections.list", false, s.live)
		route("GET", "/connections/export", "connections.export", true, s.live)
	}
}

func writeInspection(w http.ResponseWriter, status int, v any) int {
	data, err := json.Marshal(v)
	if err != nil {
		return http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err = w.Write(data); err != nil {
		return -1 // Headers already sent. Record the failed transfer in the audit log.
	}
	return 0
}

func inspectionError(err error) int {
	switch {
	case errors.Is(err, adminsnapshot.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, centrifuge.ErrorBadRequest):
		return http.StatusBadRequest
	case errors.Is(err, centrifuge.ErrorTooManyRequests):
		return http.StatusTooManyRequests
	default:
		return http.StatusServiceUnavailable
	}
}

func (s inspection) create(w http.ResponseWriter, r *http.Request) int {
	var req adminsnapshot.Request
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if r.URL.RawQuery != "" || dec.Decode(&req) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || req.Kind != adminsnapshot.Connections && req.Kind != adminsnapshot.Channels {
		return http.StatusBadRequest
	}
	if req.User != nil && (req.Kind != adminsnapshot.Connections || len(*req.User) > 16<<10) {
		return http.StatusBadRequest
	}
	if _, _, err := labels.CompileFilter(req.LabelFilter); err != nil {
		return http.StatusBadRequest
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	m := adminsnapshot.Meta{ID: uuid.NewString(), Kind: req.Kind, CreatedAt: now, ExpiresAt: now.Add(s.ttl)}
	known, responded, err := s.cluster.Gather(r.Context(), m, req)
	if err != nil {
		return inspectionError(err)
	}
	m.NodesKnown, m.NodesResponded, m.Partial = known, responded, len(known) != len(responded)
	if !time.Now().Before(m.ExpiresAt) {
		return http.StatusServiceUnavailable
	}
	if err = s.store.Save(r.Context(), m); err != nil {
		return inspectionError(err)
	}
	return writeInspection(w, http.StatusCreated, m)
}

func rowCursor(first, second string) string {
	raw, _ := json.Marshal([]string{first, second})
	return base64.RawURLEncoding.EncodeToString(raw)
}

type inspectionQuery struct {
	page        adminsnapshot.Page
	labelFilter string
}

func parseInspectionQuery(raw string, list, live bool) (inspectionQuery, error) {
	var q inspectionQuery
	q.page.Limit = 100
	invalid := centrifuge.ErrorBadRequest
	if len(raw) > 64<<10 {
		return q, invalid
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return q, invalid
	}
	for k, vs := range values {
		if len(vs) != 1 || vs[0] == "" {
			return q, invalid
		}
		v := vs[0]
		switch k {
		case "limit":
			limit, err := strconv.Atoi(v)
			if err != nil || limit < 1 || limit > 500 {
				return q, invalid
			}
			q.page.Limit = limit
		case "cursor":
			data, err := base64.RawURLEncoding.DecodeString(v)
			var pair []string
			if err != nil || json.Unmarshal(data, &pair) != nil || len(pair) != 2 || pair[0] == "" || pair[1] == "" {
				return q, invalid
			}
			q.page.AfterNode, q.page.AfterKey = pair[0], pair[1]
		case "user", "channel":
			if list || len(v) > 16384 {
				return q, invalid
			}
			if k == "user" {
				q.page.User = v
			} else {
				q.page.Channel = v
			}
		case "label_filter":
			if !live {
				return q, invalid
			}
			q.labelFilter = v
		default:
			return q, invalid
		}
	}
	return q, nil
}

func (s inspection) list(w http.ResponseWriter, r *http.Request) int {
	q, err := parseInspectionQuery(r.URL.RawQuery, true, false)
	if err != nil {
		return http.StatusBadRequest
	}
	var before time.Time
	if q.page.AfterNode != "" {
		before, err = time.Parse(time.RFC3339Nano, q.page.AfterNode)
		if err != nil || !canonicalID(q.page.AfterKey) {
			return http.StatusBadRequest
		}
	}
	result, err := s.store.List(r.Context(), before, q.page.AfterKey, q.page.Limit+1)
	if err != nil {
		return inspectionError(err)
	}
	var next string
	if len(result) > q.page.Limit {
		result = result[:q.page.Limit]
		last := result[len(result)-1]
		next = rowCursor(last.CreatedAt.UTC().Format(time.RFC3339Nano), last.ID)
	}
	if result == nil {
		result = []adminsnapshot.Meta{}
	}
	return writeInspection(w, http.StatusOK, struct {
		Snapshots []adminsnapshot.Meta `json:"snapshots"`
		Next      string               `json:"next_cursor,omitempty"`
	}{result, next})
}

func canonicalID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

func (s inspection) metadata(r *http.Request) (adminsnapshot.Meta, error) {
	id := r.PathValue("id")
	if !canonicalID(id) {
		return adminsnapshot.Meta{}, centrifuge.ErrorBadRequest
	}
	return s.store.Get(r.Context(), id)
}

func (s inspection) info(w http.ResponseWriter, r *http.Request) int {
	if r.URL.RawQuery != "" {
		return http.StatusBadRequest
	}
	m, err := s.metadata(r)
	if err != nil {
		return inspectionError(err)
	}
	return writeInspection(w, http.StatusOK, m)
}

type inspectionPage struct {
	Rows []adminsnapshot.Row `json:"rows"`
	Next string              `json:"next_cursor,omitempty"`
}

func inspectionRows(rows []adminsnapshot.Row, limit int) inspectionPage {
	if rows == nil {
		rows = []adminsnapshot.Row{}
	}
	page := inspectionPage{Rows: rows}
	if len(rows) > limit {
		page.Rows = rows[:limit]
		last := rows[limit-1]
		page.Next = rowCursor(last.Node, last.Key)
	}
	return page
}

func (s inspection) rows(w http.ResponseWriter, r *http.Request) int {
	q, err := parseInspectionQuery(r.URL.RawQuery, false, false)
	if err != nil {
		return http.StatusBadRequest
	}
	m, err := s.metadata(r)
	if err != nil {
		return inspectionError(err)
	}
	if m.Kind == adminsnapshot.Channels && q.page.User != "" {
		return http.StatusBadRequest
	}
	q.page.Limit++
	rows, err := s.store.Rows(r.Context(), m, q.page)
	if err != nil {
		return inspectionError(err)
	}
	if strings.HasSuffix(r.URL.Path, "/export") {
		w.Header().Set("Content-Disposition", `attachment; filename="snapshot.json"`)
	}
	return writeInspection(w, http.StatusOK, struct {
		Snapshot adminsnapshot.Meta `json:"snapshot"`
		inspectionPage
	}{m, inspectionRows(rows, q.page.Limit-1)})
}

func (s inspection) live(w http.ResponseWriter, r *http.Request) int {
	q, err := parseInspectionQuery(r.URL.RawQuery, false, true)
	if err != nil {
		return http.StatusBadRequest
	}
	req := adminsnapshot.Request{Kind: adminsnapshot.Connections}
	if q.labelFilter != "" {
		d := json.NewDecoder(strings.NewReader(q.labelFilter))
		d.DisallowUnknownFields()
		if d.Decode(&req.LabelFilter) != nil || req.LabelFilter == nil || d.Decode(new(json.RawMessage)) != io.EOF {
			return http.StatusBadRequest
		}
		if _, _, err := labels.CompileFilter(req.LabelFilter); err != nil {
			return http.StatusBadRequest
		}
	}
	q.page.Limit++
	rows, known, responded, err := s.cluster.Live(r.Context(), req, q.page)
	if err != nil {
		return inspectionError(err)
	}
	if strings.HasSuffix(r.URL.Path, "/export") {
		w.Header().Set("Content-Disposition", `attachment; filename="connections.json"`)
	}
	return writeInspection(w, http.StatusOK, struct {
		NodesKnown     []string `json:"nodes_known"`
		NodesResponded []string `json:"nodes_responded"`
		Partial        bool     `json:"partial"`
		inspectionPage
	}{known, responded, len(known) != len(responded), inspectionRows(rows, q.page.Limit-1)})
}
