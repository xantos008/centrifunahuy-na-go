// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"net/http"
	"strings"

	"github.com/xantos008/centrifunahuy-na-go/internal/api"

	"github.com/rs/zerolog/log"
)

type role uint8

const (
	roleAnonymous role = iota
	roleViewer
	roleAdmin
)

type identity struct {
	role              role
	actor, auth, csrf string
	csrfDenied        bool
}

func (id identity) authenticated() bool {
	return !id.csrfDenied && (id.role == roleAdmin || id.role == roleViewer)
}

func legacyIdentity(cfg Config, r *http.Request) identity {
	if cfg.Insecure {
		return identity{role: roleAdmin, actor: "admin", auth: "insecure"}
	}
	parts := strings.Fields(r.Header.Get("Authorization"))
	if cfg.Secret != "" && len(parts) == 2 && strings.EqualFold(parts[0], "token") && checkSecureAdminToken(cfg.Secret, parts[1]) {
		return identity{role: roleAdmin, actor: "admin", auth: "password"}
	}
	return identity{auth: "password"}
}

func (h *Handler) commandHandler(commands *api.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := h.authenticate(r)
		audit := h.audit.start(w, r)
		if !id.authenticated() {
			audit.record(r, id, "api.access", "denied")
			if id.role == roleAnonymous {
				if h.config.Secret == "" && !h.config.OIDC.Enabled {
					log.Error().Msg("no admin secret key found in configuration")
				}
				w.WriteHeader(http.StatusUnauthorized)
			} else {
				w.WriteHeader(http.StatusForbidden)
			}
			return
		}
		allow := func(m api.CommandMethodType) bool { return id.role == roleAdmin || viewerMayRun(m) }
		var observe func(*api.LegacyCommand, string)
		if audit != nil {
			observe = func(cmd *api.LegacyCommand, result string) { audit.command(r, id, cmd, result) }
		}
		commands.ServeLegacy(w, r, allow, observe)
	}
}

func viewerMayRun(method api.CommandMethodType) bool {
	switch method {
	case api.Command_PRESENCE, api.Command_PRESENCE_STATS, api.Command_HISTORY,
		api.Command_CHANNELS, api.Command_INFO, api.Command_CONNECTIONS,
		api.Command_GET_USER_STATUS, api.Command_MAP_READ_STATE,
		api.Command_MAP_READ_STREAM, api.Command_MAP_STATS:
		return true
	default:
		return false
	}
}
