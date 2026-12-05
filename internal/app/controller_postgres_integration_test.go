//go:build integration

// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresTopologyConfiguredControllerReplica(t *testing.T) {
	top := openPGTopology(t)
	const controllerJSON = `"controller":{"enabled":true,"type":"postgres","postgres":{
		"dsn":%q,"replica_dsn":%q,"notify_dsn":%q,"table_prefix":"replica_ctrl","poll_interval":"50ms","use_notify":true
	}}`
	cfg := func(replicaDSN, notifyDSN string) string {
		return integrationConfig(fmt.Sprintf(controllerJSON, top.primaryDSN, replicaDSN, notifyDSN))
	}

	sender, err := newTestApp(t, cfg("", ""))
	require.NoError(t, err)
	sender.node.OnSurvey(func(event centrifuge.SurveyEvent, respond centrifuge.SurveyCallback) {
		respond(centrifuge.SurveyReply{Data: event.Data})
	})
	require.NoError(t, sender.Start())
	top.waitForReplay(t)

	replicaDSN := pgTopologyDSNParam(t, top.standbyDSN, "application_name", "controller-poll")
	notifyDSN := pgTopologyDSNParam(t, top.primaryDSN, "application_name", "controller-listen")
	receiver, err := newTestApp(t, cfg(replicaDSN, notifyDSN))
	require.NoError(t, err)
	const marker = "targeted-controller-standby-survey"
	delivered := make(chan string, 1)
	receiver.node.OnSurvey(func(event centrifuge.SurveyEvent, respond centrifuge.SurveyCallback) {
		select {
		case delivered <- string(event.Data):
		default:
		}
		respond(centrifuge.SurveyReply{Data: event.Data})
	})
	require.NoError(t, receiver.Start())

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var polling bool
		require.NoError(c, top.standby.QueryRow(t.Context(), `
			SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE application_name = 'controller-poll' AND query LIKE '%FROM replica_ctrl_controller_messages%')
		`).Scan(&polling))
		require.True(c, polling)
	}, 5*time.Second, 20*time.Millisecond, "standby polling must start")
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var listening bool
		require.NoError(c, top.primary.QueryRow(t.Context(), `
			SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE application_name = 'controller-listen' AND query LIKE 'LISTEN %')
		`).Scan(&listening))
		require.True(c, listening)
	}, 5*time.Second, 20*time.Millisecond, "primary LISTEN must start")

	top.standbyReplay(t, true)
	replayPaused := true
	defer func() {
		if replayPaused {
			top.standbyReplay(t, false)
		}
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	notifier, err := pgx.Connect(ctx, top.primaryDSN)
	require.NoError(t, err)
	defer func() { _ = notifier.Close(context.Background()) }()
	_, err = notifier.Exec(ctx, "LISTEN replica_ctrl_controller_notify")
	require.NoError(t, err)

	type surveyResult struct {
		data map[string]centrifuge.SurveyResult
		err  error
	}
	survey := make(chan surveyResult, 1)
	go func() {
		result, err := sender.node.Survey(ctx, "controller-standby", []byte(marker), receiver.node.ID())
		survey <- surveyResult{data: result, err: err}
	}()
	require.Eventually(t, func() bool {
		var written bool
		return top.primary.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM replica_ctrl_controller_messages
				WHERE node_id = $1 AND position($2::bytea IN data) > 0)
		`, receiver.node.ID(), []byte(marker)).Scan(&written) == nil && written
	}, 4*time.Second, 20*time.Millisecond, "survey must be written on the primary")
	notification, err := notifier.WaitForNotification(ctx)
	require.NoError(t, err)
	require.Equal(t, "replica_ctrl_controller_notify", notification.Channel)
	select {
	case data := <-delivered:
		t.Fatalf("receiver delivered %q with WAL replay paused", data)
	case <-time.After(200 * time.Millisecond):
	}

	top.standbyReplay(t, false)
	replayPaused = false
	select {
	case response := <-survey:
		require.NoError(t, response.err)
		require.Equal(t, []byte(marker), response.data[receiver.node.ID()].Data)
	case <-ctx.Done():
		t.Fatal("controller survey did not reach the replica reader after replay")
	}
	require.Equal(t, marker, <-delivered)

	receiver.Close()
	require.Eventually(t, func() bool {
		var idle bool
		return top.standby.QueryRow(t.Context(), `
			SELECT NOT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name = 'controller-poll')
		`).Scan(&idle) == nil && idle
	}, 5*time.Second, 20*time.Millisecond, "receiver shutdown must close the replica pool")
}
