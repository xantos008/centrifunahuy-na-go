// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configredact"
)

var errInvalidConfigViewQuery = errors.New("invalid config view query")

func configViewNonDefaults(query string) (bool, error) {
	if query == "" {
		return false, nil
	}
	if len(query) > 128 || strings.Contains(query, "&") {
		return false, errInvalidConfigViewQuery
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return false, errInvalidConfigViewQuery
	}
	raw := values["non_defaults"]
	if len(values) != 1 || len(raw) != 1 {
		return false, errInvalidConfigViewQuery
	}
	switch raw[0] {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, errInvalidConfigViewQuery
	}
}

func (h *Handler) mountConfigView(prefix string, current *config.Container) error {
	defaults, err := config.ViewDefaults()
	if err != nil {
		return err
	}
	startup := current.ConfigRef()
	h.mux.HandleFunc(strings.TrimRight(prefix, "/")+"/admin/x/v1/config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := h.authenticate(r)
		audit := h.audit.start(w, r)
		result := "error"
		defer func() { audit.record(r, id, "config.view", result) }()
		if !id.authenticated() {
			result = "denied"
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
		nonDefaults, err := configViewNonDefaults(r.URL.RawQuery)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		effective := config.EffectiveView(startup, current.ConfigRef())
		configView := configredact.BuildAdmin(effective, defaults, nonDefaults)
		data, err := json.Marshal(configView)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write(data); err == nil {
			result = "ok"
		}
	})
	return nil
}
