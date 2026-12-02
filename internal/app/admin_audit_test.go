// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAdminAuditPostgresInvalidDSN(t *testing.T) {
	const database = `"database":{"enabled":true,"postgresql":{"dsn":"invalid-dev-audit-dsn"}}`
	a, err := newTestApp(t, `{"admin":{"enabled":true,"audit":{"log":{"enabled":true}}},`+database+`}`)
	require.NoError(t, err)
	require.Nil(t, a.adminAudit)
	a.Close()

	logs := &logRecorder{}
	_, err = newTestApp(t, `{"admin":{"enabled":true,"audit":{"log":{"enabled":true},"postgresql":{"enabled":true}}},`+database+`}`, logs)
	require.ErrorContains(t, err, "error initializing admin audit PostgreSQL storage")
	require.NotContains(t, err.Error(), "invalid-dev-audit-dsn")
	require.Contains(t, logs.String(), "error initializing admin audit PostgreSQL storage")
	require.NotContains(t, logs.String(), "invalid-dev-audit-dsn")
}

func TestAdminAuditExportMounted(t *testing.T) {
	const prefix = "/ops"
	const databasePassword = "development-audit-db-password"
	dsn := "postgres://audit:" + databasePassword + "@localhost/audit?sslmode=disable&host=" + url.QueryEscape(t.TempDir())
	for _, tc := range []struct {
		name    string
		durable bool
		status  int
	}{
		{"process log only", false, http.StatusNotFound},
		{"PostgreSQL unavailable", true, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := fmt.Sprintf(`{
				"admin": {"enabled": true, "handler_prefix": %q, "password": "development-admin-password",
					"secret": "development-admin-signing-secret", "audit": {
						"log": {"enabled": true}, "postgresql": {"enabled": %t}}},
				"database": {"enabled": true, "postgresql": {"dsn": %q}}
			}`, prefix+"/", tc.durable, dsn)
			a, err := newTestApp(t, cfg)
			require.NoError(t, err)
			mux, _, err := a.Mux(HandlerAdmin, nil, nil)
			require.NoError(t, err)

			login := httptest.NewRequest(http.MethodPost, prefix+"/admin/auth", strings.NewReader("password=development-admin-password"))
			login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, login)
			require.Equal(t, http.StatusOK, res.Code)
			var credentials struct {
				Token string `json:"token"`
			}
			require.NoError(t, json.NewDecoder(res.Body).Decode(&credentials))
			require.NotEmpty(t, credentials.Token)

			export := httptest.NewRequest(http.MethodGet, prefix+"/admin/x/v1/audit/export", nil)
			export.Header.Set("Authorization", "token "+credentials.Token)
			res = httptest.NewRecorder()
			mux.ServeHTTP(res, export)
			require.Equal(t, tc.status, res.Code)
			require.NotContains(t, res.Body.String(), databasePassword)
		})
	}
}

func TestAdminAuditReloadRequiresRestart(t *testing.T) {
	const durableConfig = `{
		"admin":{"enabled":true,"audit":{"log":{"enabled":true},"postgresql":{"enabled":true}}},
		"database":{"enabled":true,"postgresql":{"dsn":%q}}
	}`
	for _, tc := range []struct {
		name   string
		before string
		after  string
	}{
		{
			"process log",
			`{"admin":{"enabled":true}}`,
			`{"admin":{"enabled":true,"audit":{"log":{"enabled":true}}}}`,
		},
		{
			"database connection",
			fmt.Sprintf(durableConfig, "postgres://127.0.0.1:5432/audit"),
			fmt.Sprintf(durableConfig, "postgres://127.0.0.1:5432/other"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := newTestApp(t, tc.before)
			require.NoError(t, err)
			old := a.container.ConfigRef()
			require.NoError(t, os.WriteFile(a.configFile, []byte(tc.after), 0o600))
			require.ErrorContains(t, a.reloadFromFile(), "admin audit configuration changed and requires a restart")
			require.Equal(t, old.Admin.Audit, a.container.ConfigRef().Admin.Audit)
			require.Equal(t, old.Database, a.container.ConfigRef().Database)
		})
	}
}
