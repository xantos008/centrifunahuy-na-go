// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/centrifugal/centrifuge"

	"github.com/xantos008/centrifunahuy-na-go/internal/adminaudit"
	"github.com/xantos008/centrifunahuy-na-go/internal/adminsnapshot"
	"github.com/xantos008/centrifunahuy-na-go/internal/api"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configredact"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/revocation"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/userstatus"
	"github.com/xantos008/centrifunahuy-na-go/internal/survey"
)

const inspectorConnectionLimit = 100

type inspector struct {
	config   *config.Container
	startup  *config.Config
	defaults configtypes.ChannelOptions
	cluster  *adminsnapshot.Gatherer
	executor *api.Executor
	revoke   *revocation.Manager
}

type inspectorResponse struct {
	Type    string            `json:"type"`
	Entity  string            `json:"entity"`
	Partial bool              `json:"partial"`
	Errors  []string          `json:"errors,omitempty"`
	User    *inspectorUser    `json:"user,omitempty"`
	Channel *inspectorChannel `json:"channel,omitempty"`
}

type inspectorUser struct {
	Connections             *inspectorConnections `json:"connections,omitempty"`
	Status                  *inspectorStatus      `json:"status,omitempty"`
	Block                   *inspectorBlock       `json:"block,omitempty"`
	InvalidateTokensStorage string                `json:"invalidate_tokens_storage,omitempty"`
	RevokeTokenStorage      string                `json:"revoke_token_storage,omitempty"`
}

type inspectorConnection struct {
	Node      string `json:"node"`
	Key       string `json:"key"`
	Transport string `json:"transport"`
}

type inspectorConnections struct {
	Rows           []inspectorConnection `json:"rows"`
	NodesKnown     []string              `json:"nodes_known"`
	NodesResponded []string              `json:"nodes_responded"`
	Truncated      bool                  `json:"truncated"`
}

type inspectorStatus struct {
	Active int64 `json:"active"`
	Online int64 `json:"online"`
}

type inspectorBlock struct {
	Blocked *bool  `json:"blocked,omitempty"`
	Storage string `json:"storage"`
}

type inspectorChannel struct {
	Namespace string                `json:"namespace"`
	Pattern   string                `json:"pattern,omitempty"`
	Options   configredact.Response `json:"options"`
	Presence  *inspectorPresence    `json:"presence,omitempty"`
	History   *inspectorHistory     `json:"history,omitempty"`
	Map       *inspectorMap         `json:"map,omitempty"`
}

type inspectorPresence struct {
	NumClients uint32 `json:"num_clients"`
	NumUsers   uint32 `json:"num_users"`
}

type inspectorHistory struct {
	Offset uint64 `json:"offset"`
	Epoch  string `json:"epoch"`
}

type inspectorMap struct {
	NumKeys int32 `json:"num_keys"`
}

var errInvalidInspectorQuery = errors.New("invalid inspector query")

func parseInspectorQuery(raw string) (kind, entity string, err error) {
	// An encoded byte can take three query bytes. Bound the raw input before
	// parsing and reject empty, duplicate, or unrelated parameters.
	if len(raw) > 3*userstatus.MaxUserBytes+32 || strings.Count(raw, "&") != 1 {
		return "", "", errInvalidInspectorQuery
	}
	values, err := url.ParseQuery(raw)
	if err != nil || len(values["type"]) != 1 || len(values["entity"]) != 1 {
		return "", "", errInvalidInspectorQuery
	}
	kind, entity = values.Get("type"), values.Get("entity")
	if (kind != "user" && kind != "channel") || !validInspectorEntity(entity) {
		return "", "", errInvalidInspectorQuery
	}
	return kind, entity, nil
}

func validInspectorEntity(entity string) bool {
	return userstatus.ValidUser(entity) && utf8.ValidString(entity) && !strings.ContainsFunc(entity, unicode.IsControl)
}

// MountInspector installs the user and channel inspector before the admin
// handler is exposed to the HTTP listener.
func (h *Handler) MountInspector(current *config.Container, cluster *adminsnapshot.Gatherer, executor *api.Executor, revoke *revocation.Manager, caller *survey.Caller) error {
	startup := current.ConfigRef()
	if executor == nil || startup.Connections.Enabled && cluster == nil ||
		startup.UserBlock.Active() && !revoke.Enabled(revocation.Block) ||
		startup.UserTokensInvalidate.Active() && !revoke.Enabled(revocation.Invalidate) ||
		startup.Connections.Enabled && startup.TokenRevoke.Active() && (caller == nil || !revoke.Enabled(revocation.Token)) {
		return errors.New("inspector services unavailable")
	}
	defaults, err := config.ViewDefaults()
	if err != nil {
		return err
	}
	s := inspector{current, startup, defaults.Channel.WithoutNamespace, cluster, executor, revoke}
	path := strings.TrimRight(h.config.HandlerPrefix, "/") + "/admin/x/v1/inspect"
	if startup.Connections.Enabled && startup.TokenRevoke.Active() {
		h.mountInspectorConnectionToken(path+"/connection-token", caller)
	}
	h.mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := h.authenticate(r)
		a := h.audit.start(w, r)
		event := adminaudit.Event{Action: "inspector.view", Result: "error"}
		if a != nil {
			defer func() { a.emit(r, id, event) }()
		}
		if !id.authenticated() {
			event.Result = "denied"
			if id.role == roleAnonymous {
				w.WriteHeader(http.StatusUnauthorized)
			} else {
				w.WriteHeader(http.StatusForbidden)
			}
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		kind, entity, err := parseInspectorQuery(r.URL.RawQuery)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		response := inspectorResponse{Type: kind, Entity: entity}
		switch kind {
		case "user":
			event.User = auditIdentifier(entity, userstatus.MaxUserBytes)
			s.user(r.Context(), id.role == roleAdmin, &response)
		case "channel":
			event.Channel = auditIdentifier(entity, userstatus.MaxUserBytes)
			if status := s.channel(r.Context(), &response); status != 0 {
				w.WriteHeader(status)
				return
			}
		}
		if status := writeInspection(w, http.StatusOK, response); status > 0 {
			w.WriteHeader(status)
		} else if status == 0 {
			event.Result = "ok"
			if response.Partial {
				event.Result = "partial"
			}
		}
	})
	return nil
}

func (r *inspectorResponse) failed(widget string) {
	r.Partial = true
	r.Errors = append(r.Errors, widget)
}

func (h *Handler) mountInspectorConnectionToken(path string, caller *survey.Caller) {
	h.mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := h.authenticate(r)
		a := h.audit.start(w, r)
		event := adminaudit.Event{Action: "inspector.connection_token", Result: "error"}
		if a != nil {
			defer func() { a.emit(r, id, event) }()
		}
		if !id.authenticated() || id.role != roleAdmin {
			event.Result = "denied"
			if id.role == roleAnonymous {
				w.WriteHeader(http.StatusUnauthorized)
			} else {
				w.WriteHeader(http.StatusForbidden)
			}
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		user, node, clientID, err := parseInspectorConnectionTokenQuery(r.URL.RawQuery)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		event.User = auditIdentifier(user, userstatus.MaxUserBytes)
		event.Client = clientID
		uid, err := caller.ConnectionTokenUID(r.Context(), node, user, clientID)
		if err != nil {
			if errors.Is(err, centrifuge.ErrorTooManyRequests) {
				w.WriteHeader(http.StatusTooManyRequests)
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			return
		}
		if uid == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		status := writeInspection(w, http.StatusOK, struct {
			UID string `json:"uid"`
		}{uid})
		if status > 0 {
			w.WriteHeader(status)
		} else if status == 0 {
			event.Result = "ok"
		}
	})
}

func parseInspectorConnectionTokenQuery(raw string) (user, node, clientID string, err error) {
	if len(raw) > 3*userstatus.MaxUserBytes+256 || strings.Count(raw, "&") != 2 {
		return "", "", "", errInvalidInspectorQuery
	}
	values, err := url.ParseQuery(raw)
	if err != nil || len(values["user"]) != 1 || len(values["node"]) != 1 || len(values["client"]) != 1 {
		return "", "", "", errInvalidInspectorQuery
	}
	user, node, clientID = values.Get("user"), values.Get("node"), values.Get("client")
	if !validInspectorEntity(user) || !canonicalID(node) || !canonicalID(clientID) {
		return "", "", "", errInvalidInspectorQuery
	}
	return user, node, clientID, nil
}

func (s inspector) user(ctx context.Context, admin bool, response *inspectorResponse) {
	user := response.Entity
	result := &inspectorUser{}
	response.User = result
	if s.startup.Connections.Enabled {
		rows, known, responded, err := s.cluster.Live(ctx, adminsnapshot.Request{Kind: adminsnapshot.Connections}, adminsnapshot.Page{
			User: user, Limit: inspectorConnectionLimit + 1,
		})
		if err != nil {
			response.failed("connections")
		}
		response.Partial = response.Partial || len(known) != len(responded)
		connections := &inspectorConnections{
			Rows:           make([]inspectorConnection, 0, min(len(rows), inspectorConnectionLimit)),
			NodesKnown:     known,
			NodesResponded: responded,
			Truncated:      len(rows) > inspectorConnectionLimit,
		}
		if connections.NodesKnown == nil {
			connections.NodesKnown = []string{}
		}
		if connections.NodesResponded == nil {
			connections.NodesResponded = []string{}
		}
		for _, row := range rows[:min(len(rows), inspectorConnectionLimit)] {
			connections.Rows = append(connections.Rows, inspectorConnection{row.Node, row.Key, row.Transport})
		}
		result.Connections = connections
	}
	if s.startup.UserStatus.Enabled {
		status := s.executor.GetUserStatus(ctx, &apiproto.GetUserStatusRequest{Users: []string{user}}).GetResult().GetStatuses()
		if len(status) != 1 {
			response.failed("status")
		} else {
			result.Status = &inspectorStatus{status[0].GetActive(), status[0].GetOnline()}
		}
	}
	if setting := s.startup.UserBlock; setting.Active() {
		result.Block = &inspectorBlock{Storage: inspectorStorage(setting)}
		blocked, err := s.revoke.Blocked(user)
		if err != nil {
			response.failed("block")
		} else {
			result.Block.Blocked = &blocked
		}
	}
	if setting := s.startup.UserTokensInvalidate; setting.Active() {
		result.InvalidateTokensStorage = inspectorStorage(setting)
	}
	if setting := s.startup.TokenRevoke; admin && s.startup.Connections.Enabled && setting.Active() {
		result.RevokeTokenStorage = inspectorStorage(setting)
	}
}

func inspectorStorage(setting configtypes.Revocation) string {
	if setting.StorageType == "" {
		return "memory"
	}
	return setting.StorageType
}

func (s inspector) channel(ctx context.Context, response *inspectorResponse) int {
	channel := response.Entity
	if maxLength := s.startup.Channel.MaxLength; maxLength > 0 && len(channel) > maxLength {
		return http.StatusBadRequest
	}
	namespace, rest, opts, found, err := s.config.ChannelOptions(channel)
	if err != nil {
		return http.StatusInternalServerError
	}
	if !found {
		return http.StatusNotFound
	}
	valid, err := s.config.ValidChannelName(channel, rest, opts)
	if err != nil {
		return http.StatusInternalServerError
	}
	if !valid {
		return http.StatusBadRequest
	}
	result := &inspectorChannel{
		Namespace: namespace, Pattern: opts.Pattern,
		Options: configredact.BuildAdmin(opts, s.defaults, false),
	}
	response.Channel = result
	if opts.Presence {
		presence := s.executor.PresenceStats(ctx, &apiproto.PresenceStatsRequest{Channel: channel}).GetResult()
		if presence == nil {
			response.failed("presence")
		} else {
			result.Presence = &inspectorPresence{presence.GetNumClients(), presence.GetNumUsers()}
		}
	}
	if opts.HistorySize > 0 && opts.HistoryTTL > 0 {
		// A zero limit retrieves just the stream position.
		history := s.executor.History(ctx, &apiproto.HistoryRequest{Channel: channel, Limit: 0}).GetResult()
		if history == nil {
			response.failed("history")
		} else {
			result.History = &inspectorHistory{history.GetOffset(), history.GetEpoch()}
		}
	}
	switch opts.SubscriptionType {
	case "map", "map_clients", "map_users":
		stats := s.executor.MapStats(ctx, &apiproto.MapStatsRequest{Channel: channel}).GetResult()
		if stats == nil {
			response.failed("map")
		} else {
			result.Map = &inspectorMap{stats.GetNumKeys()}
		}
	}
	return 0
}
