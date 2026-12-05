// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configredact"
)

func TestSharedDatabaseConfig(t *testing.T) {
	defaults := DefaultConfig()
	require.EqualValues(t, 16, defaults.Database.PostgreSQL.PoolMaxSize)
	const primary = "postgres://primary-user:primary-secret@localhost/database"
	const replica = "postgres://replica-user:replica-secret@localhost/internal?application_name=private"
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"database": {"enabled": true, "postgresql": {
			"dsn":"`+primary+`", "replica_dsn":["`+replica+`"], "pool_max_size":4
		}}
	}`), 0o600))
	t.Setenv(brand.EnvVar("DATABASE_POSTGRESQL_POOL_MAX_SIZE"), "2")
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.EqualValues(t, 2, cfg.Database.PostgreSQL.MaxConnections())
	require.Equal(t, []string{replica}, cfg.Database.PostgreSQL.ReplicaDSN)
	require.NoError(t, cfg.Validate())

	projected, err := json.Marshal(configredact.BuildAdmin(cfg, defaults, true))
	require.NoError(t, err)
	require.Contains(t, string(projected), "pool_max_size")
	for _, private := range []string{"primary-user", "primary-secret", "replica-user", "replica-secret", "application_name"} {
		require.NotContains(t, string(projected), private)
	}

	cfg.Database.PostgreSQL.ReplicaDSN = []string{"host=127.0.0.1 password=private port=incorrect"}
	err = cfg.Validate()
	require.ErrorContains(t, err, "database.postgresql.replica_dsn[0] is invalid")
	require.NotContains(t, err.Error(), "private")
	cfg.Database.PostgreSQL.PoolMaxSize = -1
	require.ErrorContains(t, cfg.Validate(), "database.postgresql.pool_max_size")
}
