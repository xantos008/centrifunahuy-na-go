// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
)

func TestConfigAdminAudit(t *testing.T) {
	cfg, _ := getConfig(t, "")
	require.False(t, cfg.Admin.Audit.Log.Enabled)
	require.False(t, cfg.Admin.Audit.PostgreSQL.Enabled)
	require.NoError(t, cfg.Validate())

	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"admin": {"enabled": true, "audit": {"log": {"enabled": true}, "postgresql": {"enabled": true}}},
		"database": {"enabled": true, "postgresql": {"dsn": "postgres://127.0.0.1:5432/audit"}}
	}`), 0o600))
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.True(t, cfg.Admin.Audit.Log.Enabled)
	require.True(t, cfg.Admin.Audit.PostgreSQL.Enabled)
	require.NoError(t, cfg.Validate())

	cfg.Admin.Audit.Log.Enabled = false
	require.ErrorContains(t, cfg.Validate(), "admin.audit.postgresql.enabled requires admin.audit.log.enabled")
	cfg.Admin.Audit.Log.Enabled = true
	cfg.Database.Enabled = false
	require.ErrorContains(t, cfg.Validate(), "admin.audit.postgresql.enabled requires database.enabled")
	cfg.Database.Enabled = true
	cfg.Database.PostgreSQL.DSN = " \t"
	require.ErrorContains(t, cfg.Validate(), "database.postgresql.dsn")
}

func TestConfigAdminAuditEnv(t *testing.T) {
	for _, mode := range []brand.Mode{brand.ModeDefault, brand.ModeCentrifugo} {
		t.Run(string(mode), func(t *testing.T) {
			previous := brand.Current()
			brand.Set(mode)
			t.Cleanup(func() { brand.Set(previous) })
			t.Setenv(brand.EnvVar("ADMIN_AUDIT_LOG_ENABLED"), "true")
			t.Setenv(brand.EnvVar("ADMIN_AUDIT_POSTGRESQL_ENABLED"), "true")
			t.Setenv(brand.EnvVar("DATABASE_ENABLED"), "true")
			t.Setenv(brand.EnvVar("DATABASE_POSTGRESQL_DSN"), "postgres://127.0.0.1:5432/audit")

			cfg, meta := getConfig(t, "")
			require.Empty(t, meta.UnknownEnvs)
			require.True(t, cfg.Admin.Audit.Log.Enabled)
			require.True(t, cfg.Admin.Audit.PostgreSQL.Enabled)
			require.NoError(t, cfg.Validate())
		})
	}
}
