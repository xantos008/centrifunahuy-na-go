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

func TestPostgresControllerReplicaConfig(t *testing.T) {
	defaults := DefaultConfig()
	require.Empty(t, defaults.Controller.Postgres.ReplicaDSN)
	const urlDSN = "postgres://fixture-user:fixture-password@localhost/fixture-database"
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"controller":{"enabled":true,"type":"postgres","postgres":{
		"dsn":"postgres://localhost/control",
		"replica_dsn":"`+urlDSN+`"
	}}}`), 0o600))

	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.Equal(t, urlDSN, cfg.Controller.Postgres.ReplicaDSN)
	require.NoError(t, cfg.Validate())

	for _, dsn := range []string{urlDSN, "host=localhost dbname=fixture-database user=fixture-user password=fixture-password"} {
		t.Setenv(brand.EnvVar("CONTROLLER_POSTGRES_REPLICA_DSN"), dsn)
		cfg, meta = getConfig(t, path)
		require.Empty(t, meta.UnknownEnvs)
		require.Equal(t, dsn, cfg.Controller.Postgres.ReplicaDSN)
		require.NoError(t, cfg.Validate())
		for _, view := range []configredact.Response{
			configredact.Build(cfg, defaults, configredact.Options{}),
			configredact.BuildAdmin(cfg, defaults, true),
		} {
			projected, err := json.Marshal(view)
			require.NoError(t, err)
			require.Contains(t, string(projected), "replica_dsn")
			for _, secret := range []string{"fixture-password", "fixture-user", "fixture-database"} {
				require.NotContains(t, string(projected), secret)
			}
		}
	}

	for _, dsn := range []string{" ", "host=localhost password=fixture-password port=invalid"} {
		cfg.Controller.Postgres.ReplicaDSN = dsn
		err := cfg.Validate()
		require.ErrorContains(t, err, "controller.postgres.replica_dsn is invalid")
		require.NotContains(t, err.Error(), "fixture-password")
	}
}
