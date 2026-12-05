package controllers

import (
	"strings"
	"testing"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestConfiguredPostgresControllerReplicaPool(t *testing.T) {
	node, err := centrifuge.New(centrifuge.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = node.Shutdown(t.Context()) })

	cfg := configtypes.PostgresController{
		DSN:            "postgres://primary/control?sslmode=disable",
		SkipSchemaInit: true,
	}
	primaryOnly, err := newConfiguredPostgresController(node, cfg)
	require.NoError(t, err)
	require.Same(t, primaryOnly.pool, primaryOnly.getReadPool())
	require.NoError(t, primaryOnly.Close(t.Context()))

	cfg.ReplicaDSN = "host=standby,another-standby dbname=control sslmode=prefer pool_max_conns=12"
	cfg.TLS = configtypes.TLSConfig{Enabled: true, ServerName: "standby.test"}
	replicated, err := newConfiguredPostgresController(node, cfg)
	require.NoError(t, err)
	readPool := replicated.getReadPool()
	require.NotSame(t, replicated.pool, readPool)
	require.Equal(t, replicated.pool.Stat().MaxConns(), readPool.Stat().MaxConns())
	require.EqualValues(t, 8, readPool.Stat().MaxConns())
	conn := readPool.Config().ConnConfig
	require.Equal(t, "standby", conn.Host)
	require.Equal(t, "standby.test", conn.TLSConfig.ServerName)
	for _, fallback := range conn.Fallbacks {
		require.NotNil(t, fallback.TLSConfig)
		require.Equal(t, "standby.test", fallback.TLSConfig.ServerName)
	}
	require.NoError(t, replicated.Close(t.Context()))
	_, err = readPool.Acquire(t.Context())
	require.ErrorContains(t, err, "closed pool")
}

// A table prefix reaches DDL unquoted, so one PostgreSQL can't parse has to be
// caught at construction — otherwise it surfaces much later as a syntax error
// naming a generated table rather than the setting behind it.
func TestNewPostgresController_RejectsBadTablePrefix(t *testing.T) {
	node, err := centrifuge.New(centrifuge.Config{})
	if err != nil {
		t.Fatalf("centrifuge.New: %v", err)
	}
	t.Cleanup(func() { _ = node.Shutdown(t.Context()) })

	// Rejected before any connection is attempted, so this needs no Postgres.
	_, err = NewPostgresController(node, PostgresControllerConfig{
		DSN:         "postgres://test:test@localhost:5432/test",
		TablePrefix: "cf-prod",
	})
	if err == nil {
		t.Fatal("expected an error for a prefix PostgreSQL cannot parse unquoted")
	}
	if !strings.Contains(err.Error(), "table_prefix") {
		t.Fatalf("error should name the setting at fault, got: %v", err)
	}
}
