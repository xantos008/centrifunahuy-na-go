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
	roleForbidden
)

func legacyRole(cfg Config, r *http.Request) role {
	if cfg.Insecure {
		return roleAdmin
	}
	parts := strings.Fields(r.Header.Get("Authorization"))
	if cfg.Secret != "" && len(parts) == 2 && strings.EqualFold(parts[0], "token") && checkSecureAdminToken(cfg.Secret, parts[1]) {
		return roleAdmin
	}
	return roleAnonymous
}

func (h *Handler) commandHandler(commands *api.Handler) http.HandlerFunc {
	admin := commands.OldRoute()
	viewer := commands.FilteredOldRoute(viewerMayRun)
	return func(w http.ResponseWriter, r *http.Request) {
		switch h.authenticate(r) {
		case roleAdmin:
			admin(w, r)
		case roleViewer:
			viewer(w, r)
		case roleAnonymous:
			if h.config.Secret == "" && !h.config.OIDC.Enabled {
				log.Error().Msg("no admin secret key found in configuration")
			}
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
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
