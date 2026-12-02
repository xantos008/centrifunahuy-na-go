// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/xantos008/centrifunahuy-na-go/internal/adminaudit"
	"github.com/xantos008/centrifunahuy-na-go/internal/api"
	"github.com/xantos008/centrifunahuy-na-go/internal/logging"
)

type auditor struct {
	enabled bool
	store   adminaudit.Store
}

type requestAudit struct {
	store         adminaudit.Store
	requestID, ip string
	remaining     time.Duration
}

func (a *auditor) start(w http.ResponseWriter, r *http.Request) *requestAudit {
	if !a.enabled {
		return nil
	}
	id := uuid.NewString()
	w.Header().Set("X-Request-ID", id)
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	peer := ""
	if ip != nil {
		peer = ip.String()
	}
	return &requestAudit{store: a.store, requestID: id, ip: peer, remaining: 2 * time.Second}
}

// Fingerprint exceptionally long or non-printable identifiers so two different
// subjects with the same prefix remain distinguishable.
func auditIdentifier(value string, maxBytes int) string {
	if len(value) <= maxBytes && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0 {
		return value
	}
	sum := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (a *requestAudit) record(r *http.Request, id identity, action, result string) {
	if a != nil {
		a.emit(r, id, adminaudit.Event{Action: action, Result: result})
	}
}

func (a *requestAudit) emit(r *http.Request, id identity, e adminaudit.Event) {
	e.Time = time.Now().UTC()
	e.RequestID, e.IP, e.Auth = a.requestID, a.ip, id.auth
	e.Actor = auditIdentifier(id.actor, 1024)
	if e.Actor == "" {
		e.Actor = "anonymous"
	}
	switch id.role {
	case roleAdmin:
		e.Role = "admin"
	case roleViewer:
		e.Role = "viewer"
	default:
		e.Role = "anonymous"
	}
	if err := logging.WriteAdminAudit(e); err != nil {
		log.Error().Str("request_id", a.requestID).Msg("could not write admin audit process record")
	}
	if a.store == nil {
		return
	}
	// A disconnected client must not cancel the record of an executed action.
	// Charge all appends in a batch to one finite storage budget.
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), a.remaining)
	err := a.store.Append(ctx, e)
	cancel()
	a.remaining -= time.Since(start)
	if err != nil || a.remaining <= 0 {
		a.store = nil
		if writeErr := logging.WriteAdminAuditSinkError(a.requestID); writeErr != nil {
			log.Error().Str("request_id", a.requestID).Msg("could not write admin audit storage diagnostic")
		}
	}
}

func (a *requestAudit) command(r *http.Request, id identity, cmd *api.LegacyCommand, result string) {
	if viewerMayRun(cmd.Method) {
		return
	}
	method := strings.ToLower(api.Command_MethodType_name[int32(cmd.Method)])
	if method == "" {
		method = "unknown"
	}
	e := adminaudit.Event{Action: "api." + method, Result: result}
	addAuditTargets(&e, cmd)
	a.emit(r, id, e)
}

type auditTargetList struct {
	count  int
	values []string
}

func (l *auditTargetList) UnmarshalJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	// Let encoding/json validate the surrounding object. Reject a list of any
	// other shape without interpreting its contents as possible targets.
	kind, err := d.Token()
	if err != nil || kind != json.Delim('[') {
		return errors.New("expected array of audit target identifiers")
	}
	*l = auditTargetList{}
	for d.More() {
		var item string
		if err := d.Decode(&item); err != nil {
			return err
		}
		if l.count < 16 {
			l.values = append(l.values, auditIdentifier(item, 256))
		}
		l.count++
	}
	_, err = d.Token()
	return err
}

type auditClientTarget struct {
	User, Client string
	AllUsers     bool `json:"all_users"`
}

func (p auditClientTarget) apply(e *adminaudit.Event) {
	e.User = auditIdentifier(p.User, 4096)
	e.Client = auditIdentifier(p.Client, 4096)
	e.AllUsers = p.AllUsers
}

func addAuditTargets(e *adminaudit.Event, cmd *api.LegacyCommand) {
	// Decode only selectors meaningful for this command. In particular RPC data,
	// token IDs, filters, push content and extra JSON keys never become targets.
	switch cmd.Method {
	case api.Command_PUBLISH, api.Command_MAP_PUBLISH, api.Command_MAP_REMOVE, api.Command_MAP_CLEAR, api.Command_HISTORY_REMOVE, api.Command_SHARED_POLL_PUBLISH:
		var p struct{ Channel string }
		if json.Unmarshal(cmd.Params, &p) == nil {
			e.Channel = auditIdentifier(p.Channel, 4096)
		}
	case api.Command_SUBSCRIBE, api.Command_UNSUBSCRIBE:
		var p struct {
			Channel string
			auditClientTarget
		}
		if json.Unmarshal(cmd.Params, &p) == nil {
			p.auditClientTarget.apply(e)
			e.Channel = auditIdentifier(p.Channel, 4096)
		}
	case api.Command_REFRESH, api.Command_DISCONNECT:
		var p auditClientTarget
		if json.Unmarshal(cmd.Params, &p) == nil {
			p.apply(e)
		}
	case api.Command_INVALIDATE_USER_TOKENS:
		var p struct{ User, Channel string }
		if json.Unmarshal(cmd.Params, &p) == nil {
			e.User, e.Channel = auditIdentifier(p.User, 4096), auditIdentifier(p.Channel, 4096)
		}
	case api.Command_BLOCK_USER, api.Command_UNBLOCK_USER, api.Command_DEVICE_REGISTER, api.Command_DEVICE_TOPIC_UPDATE, api.Command_USER_TOPIC_UPDATE:
		var p struct{ User string }
		if json.Unmarshal(cmd.Params, &p) == nil {
			e.User = auditIdentifier(p.User, 4096)
		}
	case api.Command_BROADCAST:
		var p struct{ Channels auditTargetList }
		if json.Unmarshal(cmd.Params, &p) == nil {
			e.Channels, e.TargetCount = p.Channels.values, p.Channels.count
		}
	case api.Command_UPDATE_USER_STATUS, api.Command_DELETE_USER_STATUS:
		var p struct{ Users auditTargetList }
		if json.Unmarshal(cmd.Params, &p) == nil {
			e.Users, e.TargetCount = p.Users.values, p.Users.count
		}
	}
}

type loginResponse struct {
	http.ResponseWriter
	status int
}

func (w *loginResponse) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// Include attempts rejected before the password handler by its IP throttle.
func (h *Handler) passwordAudit(next http.Handler) http.Handler {
	if !h.audit.enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := h.audit.start(w, r)
		response := &loginResponse{w, http.StatusOK}
		next.ServeHTTP(response, r)
		id := identity{auth: "password"}
		result := "denied"
		if response.status == http.StatusOK {
			id.actor, id.role, result = "admin", roleAdmin, "ok"
		} else if response.status >= 500 {
			result = "error"
		}
		a.record(r, id, "login", result)
	})
}
