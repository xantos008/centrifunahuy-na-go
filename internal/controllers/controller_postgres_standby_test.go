//go:build integration

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package controllers

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestPostgresTopologyControllerReadPool(t *testing.T) {
	standbyDSN := os.Getenv("CEDRAZEKA_TEST_PG_STANDBY")
	if standbyDSN == "" || os.Getenv("CEDRAZEKA_TEST_PG_COMPOSE") == "" {
		t.Skip("requires the isolated physical standby fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	primaryDSN := getPostgresConnString(t)
	primaryConfig, err := pgxpool.ParseConfig(primaryDSN)
	require.NoError(t, err)
	readConfig, err := pgxpool.ParseConfig(standbyDSN)
	require.NoError(t, err)
	readConfig.ConnConfig.RuntimeParams["search_path"] = primaryConfig.ConnConfig.RuntimeParams["search_path"]
	readPool, err := pgxpool.NewWithConfig(ctx, readConfig)
	require.NoError(t, err)
	t.Cleanup(readPool.Close)

	standbyObserver, err := pgx.Connect(ctx, standbyDSN)
	require.NoError(t, err)
	defer func() { _ = standbyObserver.Close(context.Background()) }()
	var inRecovery bool
	require.NoError(t, standbyObserver.QueryRow(ctx, "SELECT pg_is_in_recovery()").Scan(&inRecovery))
	require.True(t, inRecovery)

	node, err := centrifuge.New(centrifuge.Config{})
	require.NoError(t, err)
	controller, err := NewPostgresController(node, PostgresControllerConfig{
		DSN:          primaryDSN,
		ReadPool:     readPool,
		UseNotify:    true,
		PollInterval: 100 * time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		require.NoError(t, controller.Close(closeCtx))
	})
	require.NoError(t, controller.pool.QueryRow(ctx, "SELECT pg_is_in_recovery()").Scan(&inRecovery))
	require.False(t, inRecovery)
	require.Same(t, readPool, controller.getReadPool())
	require.NoError(t, controller.EnsureSchema(ctx))

	require.Eventually(t, func() bool {
		var count int
		query := fmt.Sprintf("SELECT count(*) FROM %s", controller.names.messages)
		return readPool.QueryRow(ctx, query).Scan(&count) == nil
	}, 5*time.Second, 20*time.Millisecond, "controller schema replayed on the standby")

	received := make(chan string, 1)
	require.NoError(t, controller.RegisterControlEventHandler(&testControlEventHandler{
		HandleControlFunc: func(data []byte) error {
			select {
			case received <- string(data):
			default:
			}
			return nil
		},
	}))
	require.Eventually(t, controller.notifyListenerReady.Load, 3*time.Second, 20*time.Millisecond,
		"LISTEN registered on the primary")

	_, err = standbyObserver.Exec(ctx, "SELECT pg_wal_replay_pause()")
	require.NoError(t, err)
	replayPaused := true
	defer func() {
		if replayPaused {
			resumeCtx, resumeCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer resumeCancel()
			_, err := standbyObserver.Exec(resumeCtx, "SELECT pg_wal_replay_resume()")
			if err != nil {
				t.Errorf("resume standby during cleanup: %v", err)
			}
		}
	}()
	require.Eventually(t, func() bool {
		var state string
		return standbyObserver.QueryRow(ctx, "SELECT pg_get_wal_replay_pause_state()").Scan(&state) == nil && state == "paused"
	}, 3*time.Second, 20*time.Millisecond)

	const payload = "control-via-physical-standby"
	require.NoError(t, controller.PublishControl([]byte(payload), "", ""))
	var primaryData []byte
	query := fmt.Sprintf("SELECT data FROM %s ORDER BY id DESC LIMIT 1", controller.names.messages)
	require.NoError(t, controller.pool.QueryRow(ctx, query).Scan(&primaryData))
	require.Equal(t, payload, string(primaryData))

	polls := readPool.Stat().AcquireCount()
	require.Eventually(t, func() bool { return readPool.Stat().AcquireCount() >= polls+2 },
		3*time.Second, 20*time.Millisecond, "controller continued to poll through the standby while lagging")
	select {
	case unexpected := <-received:
		t.Fatalf("delivered %q before standby replay resumed", unexpected)
	default:
	}

	_, err = standbyObserver.Exec(ctx, "SELECT pg_wal_replay_resume()")
	require.NoError(t, err)
	replayPaused = false
	select {
	case update := <-received:
		require.Equal(t, payload, update)
	case <-ctx.Done():
		t.Fatal("controller did not deliver after standby replay resumed")
	}
	t.Log("write and LISTEN used the primary, polling and delayed delivery followed physical standby replay")
}
