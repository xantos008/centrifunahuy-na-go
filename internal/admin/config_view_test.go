// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configredact"
)

func viewField(t *testing.T, fields []configredact.Node, key string) configredact.Node {
	t.Helper()
	for _, field := range fields {
		if field.Key == key {
			return field
		}
	}
	t.Fatalf("missing config field %q", key)
	return configredact.Node{}
}

func TestMountedConfigView(t *testing.T) {
	const prefix, route = "/ops/", "/ops/admin/x/v1/config"
	const secret = "config-view-fixture-admin-secret"
	const redacted = "config-view-fixture-redacted"
	t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "9001")
	t.Setenv(brand.EnvVar("VAR_CONFIG_VIEW_TOKEN"), redacted+"-environment")
	filename := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(filename, []byte(`{
		"admin": {"enabled": true, "handler_prefix": "/ops/"},
		"client": {"token": {"hmac_secret_key": "`+redacted+`-jwt"}},
		"database": {"postgresql": {
			"dsn": "postgres://`+redacted+`-user:`+redacted+`-password@database.local:5432/`+redacted+`-path?`+redacted+`-query-key=`+redacted+`-query-value#`+redacted+`-fragment"
		}},
		"engine": {"redis": {"address": ["redis://`+redacted+`-token@redis.local:6379/0?bare-`+redacted+`"]}},
		"proxies": [{
			"name": "backend",
			"endpoint": "https://proxy.local/endpoint/`+redacted+`-proxy-path",
			"http": {
				"static_headers": [{"key":"`+redacted+`-header-name","value":"${`+brand.EnvVar("VAR_CONFIG_VIEW_TOKEN")+`}"}],
				"status_to_code_transforms": [{"status_code":400,"to_error":{"code":101,"message":"`+redacted+`-custom-message"}}]
			},
			"grpc": {"static_metadata": {"authorization":"Bearer `+redacted+`-metadata"}}
		}]
	}`), 0o600))
	cfg, _, err := config.GetConfig(nil, filename)
	require.NoError(t, err)
	cfg.Admin.Secret = secret
	cfg.Admin.Audit.Log.Enabled = true
	cfg.Admin.Audit.PostgreSQL.Enabled = true
	cfg.Database.Enabled = true
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	node, executor := newAdminTestExecutor(t)
	logs := captureAuditProcessLog(t, "error")
	store := &auditTestStore{}
	handler, err := newHandler(node, executor, cfg.Admin, func(r *http.Request) identity {
		if r.Header.Get("Authorization") == "Bearer viewer-fixture" {
			return identity{role: roleViewer, actor: "viewer-fixture", auth: "oidc"}
		}
		return legacyIdentity(cfg.Admin, r)
	}, store)
	require.NoError(t, err)
	require.NoError(t, handler.mountConfigView(prefix, container))
	token, err := generateSecureAdminToken(secret)
	require.NoError(t, err)
	request := func(method, path, auth string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		require.Equal(t, status, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.NotContains(t, w.Body.String(), redacted)
		require.NotContains(t, w.Body.String(), secret)
		return w
	}
	adminToken := "token " + token
	request(http.MethodGet, route, "", http.StatusUnauthorized)
	w := request(http.MethodPost, route, adminToken, http.StatusMethodNotAllowed)
	require.Equal(t, http.MethodGet, w.Header().Get("Allow"))
	for _, query := range []string{"non_defaults=", "non_defaults=True", "non_defaults=1", "non_defaults=%zz", "non_defaults", "non_defaults=true&", "non_defaults=true&non_defaults=false", "unexpected=secret-query-fixture"} {
		request(http.MethodGet, route+"?"+query, adminToken, http.StatusBadRequest)
	}

	full := request(http.MethodGet, route+"?non_defaults=false", adminToken, http.StatusOK)
	require.Equal(t, "application/json", full.Header().Get("Content-Type"))
	require.Contains(t, full.Body.String(), "postgres://•••@database.local:5432/•••?•••#•••")
	require.Contains(t, full.Body.String(), "redis://•••@redis.local:6379/•••?•••")
	viewerFull := request(http.MethodGet, route, "Bearer viewer-fixture", http.StatusOK)
	require.JSONEq(t, full.Body.String(), viewerFull.Body.String())
	var response configredact.Response
	require.NoError(t, json.Unmarshal(full.Body.Bytes(), &response))
	server := viewField(t, response.Fields, "http_server")
	port := viewField(t, server.Children, "port")
	require.Equal(t, float64(9001), port.Value)
	require.True(t, port.Overridden)
	proxies := viewField(t, response.Fields, "proxies")
	require.Len(t, proxies.Items, 1)
	timeout := viewField(t, proxies.Items[0].Children, "timeout")
	require.NotNil(t, timeout.Doc)
	require.Contains(t, timeout.Doc.Description, "Timeout")
	require.Equal(t, "1s", timeout.Value)
	require.False(t, timeout.Overridden)
	proxyHTTP := viewField(t, proxies.Items[0].Children, "http")
	headers := viewField(t, proxyHTTP.Children, "static_headers")
	require.Equal(t, "secret", headers.Kind)
	require.NotNil(t, headers.Set)
	require.True(t, *headers.Set)
	require.Empty(t, headers.Children)

	cfg.HTTP.Port = 9002 // The listener remains bound to its startup port.
	cfg.Channel.WithoutNamespace.Presence = true
	require.NoError(t, container.Reload(cfg))
	diff := request(http.MethodGet, route+"?non_defaults=true", adminToken, http.StatusOK)
	viewerDiff := request(http.MethodGet, route+"?non_defaults=true", "Bearer viewer-fixture", http.StatusOK)
	require.JSONEq(t, diff.Body.String(), viewerDiff.Body.String())
	require.NoError(t, json.Unmarshal(diff.Body.Bytes(), &response))
	server = viewField(t, response.Fields, "http_server")
	require.Len(t, server.Children, 1)
	require.Equal(t, "port", server.Children[0].Key)
	require.Equal(t, float64(9001), server.Children[0].Value)
	channel := viewField(t, response.Fields, "channel")
	withoutNamespace := viewField(t, channel.Children, "without_namespace")
	require.Len(t, withoutNamespace.Children, 1)
	require.Equal(t, "presence", withoutNamespace.Children[0].Key)
	require.Equal(t, true, withoutNamespace.Children[0].Value)
	require.NotContains(t, diff.Body.String(), `"key":"timeout"`)

	require.Len(t, store.events, 14)
	require.Equal(t, "denied", store.events[0].Result)
	require.Equal(t, "error", store.events[1].Result)
	for _, event := range store.events[len(store.events)-4:] {
		require.Equal(t, "ok", event.Result)
	}
	require.Equal(t, "viewer", store.events[len(store.events)-1].Role)
	for _, event := range store.events {
		require.Equal(t, "config.view", event.Action)
	}
	require.NotContains(t, logs(), redacted)
	require.NotContains(t, logs(), secret)
	require.NotContains(t, logs(), "secret-query-fixture")
}

func FuzzConfigViewQuery(f *testing.F) {
	for _, query := range []string{"", "non_defaults=true", "non_defaults=false", "non_defaults=0", "non_defaults=%", "non_defaults=true&non_defaults=false"} {
		f.Add(query)
	}
	f.Fuzz(func(t *testing.T, query string) {
		nonDefaults, err := configViewNonDefaults(query)
		if query == "" {
			require.NoError(t, err)
			require.False(t, nonDefaults)
			return
		}
		if err != nil {
			require.False(t, nonDefaults)
			return
		}
		require.LessOrEqual(t, len(query), 128)
		require.NotContains(t, query, "&")
		require.Equal(t, 1, strings.Count(query, "="))
		value := "false"
		if nonDefaults {
			value = "true"
		}
		values, parseErr := url.ParseQuery(query)
		require.NoError(t, parseErr)
		require.Equal(t, url.Values{"non_defaults": {value}}, values)
	})
}
