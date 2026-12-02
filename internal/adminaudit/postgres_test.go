// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package adminaudit

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

//go:embed postgres_schema.sql
var postgresSchema string

// The bootstrap DSN must point to a disposable local cluster. The test owns a
// database and two login roles and removes them when it finishes.
func TestPostgres(t *testing.T) {
	baseDSN := os.Getenv("CEDRAZEKA_AUDIT_TEST_DSN")
	if baseDSN == "" {
		t.Skip("set CEDRAZEKA_AUDIT_TEST_DSN to an administrator DSN for a disposable loopback PostgreSQL cluster")
	}
	bootstrap, err := url.Parse(baseDSN)
	require.NoError(t, err)
	require.Contains(t, []string{"postgres", "postgresql"}, bootstrap.Scheme)
	require.Contains(t, []string{"localhost", "127.0.0.1", "::1"}, bootstrap.Hostname())
	require.Empty(t, bootstrap.Query().Get("host"))
	require.Empty(t, bootstrap.Query().Get("hostaddr"))

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, baseDSN)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, admin.Close(context.Background()))
	})
	var suffix [6]byte
	_, err = rand.Read(suffix[:])
	require.NoError(t, err)
	tag := hex.EncodeToString(suffix[:])
	name := "audit_test_" + tag
	owner := name + "_owner"
	login := name + "_login"
	// The password is unique to this temporary login.
	password := "local_" + tag

	exec := func(ctx context.Context, conn *pgx.Conn, sql string, args ...any) {
		t.Helper()
		_, err := conn.Exec(ctx, sql, args...)
		require.NoError(t, err)
	}
	cleanupSQL := func(sql string) {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			exec(ctx, admin, sql)
		})
	}
	exec(ctx, admin, "CREATE ROLE cedrazeka_audit_service NOLOGIN")
	cleanupSQL("DROP ROLE cedrazeka_audit_service")
	exec(ctx, admin, "CREATE ROLE "+owner)
	cleanupSQL("DROP ROLE " + owner)
	exec(ctx, admin, "CREATE ROLE "+login+" LOGIN PASSWORD '"+password+"'")
	cleanupSQL("DROP ROLE " + login)
	exec(ctx, admin, "GRANT cedrazeka_audit_service TO "+login)
	exec(ctx, admin, "CREATE DATABASE "+name+" OWNER "+owner)
	cleanupSQL("DROP DATABASE " + name + " WITH (FORCE)")

	testDSN := *bootstrap
	testDSN.Path = "/" + name
	migrate, err := pgx.Connect(ctx, testDSN.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, migrate.Close(context.Background()))
	})
	exec(ctx, migrate, "SET ROLE "+owner)
	exec(ctx, migrate, postgresSchema)

	testDSN.User = url.UserPassword(login, password)
	dsn := testDSN.String()
	store, err := NewPostgres(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(store.Close)

	event := Event{
		Time: time.Date(2026, 12, 2, 1, 2, 3, 456789000, time.UTC), RequestID: "req-1",
		Action: "publish", Actor: "a'ctor", Auth: "oidc", Role: "admin", IP: "::1",
		Channel: "audit:test", User: "u", Client: "c", Result: "success",
		Channels: []string{"audit:test", "audit:extra"}, Users: []string{"u", "u2"}, TargetCount: 20,
	}

	t.Run("append and bounded pagination", func(t *testing.T) {
		id, err := store.LastID(ctx)
		require.NoError(t, err)
		require.Zero(t, id)
		require.NoError(t, store.Append(ctx, event))

		second := event
		second.Action = "unsubscribe"
		second.Users = nil
		second.AllUsers = true
		require.NoError(t, store.Append(ctx, second))
		through, err := store.LastID(ctx)
		require.NoError(t, err)
		third := event
		third.Actor = "different"
		require.NoError(t, store.Append(ctx, third))
		last, err := store.LastID(ctx)
		require.NoError(t, err)
		require.Greater(t, last, through)

		rows, err := store.List(ctx, Filter{Limit: 1, Through: through})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, event, rows[0].Event)
		next, err := store.List(ctx, Filter{After: rows[0].ID, Through: through})
		require.NoError(t, err)
		require.Equal(t, []Row{{ID: through, Event: second}}, next)

		for _, test := range []struct {
			name   string
			filter Filter
			want   []Event
		}{
			{"actor", Filter{Actor: event.Actor, Through: last}, []Event{event, second}},
			{"action", Filter{Action: event.Action, Through: last}, []Event{event, third}},
			{"both", Filter{Actor: event.Actor, Action: event.Action, Through: last}, []Event{event}},
			{"empty upper bound", Filter{}, []Event{}},
			{"no matches", Filter{Actor: strings.ToUpper(event.Actor), Through: last}, []Event{}},
		} {
			t.Run(test.name, func(t *testing.T) {
				rows, err := store.List(ctx, test.filter)
				require.NoError(t, err)
				got := make([]Event, 0, len(rows))
				for _, row := range rows {
					got = append(got, row.Event)
				}
				require.Equal(t, test.want, got)
			})
		}

		exec(ctx, migrate, `
INSERT INTO cedrazeka_audit.events
    (scope, event_time, request_id, action, actor, auth, role, ip, channel, user_id, client, result)
SELECT 'other', event_time, request_id, action, actor, auth, role, ip, channel, user_id, client, result
FROM cedrazeka_audit.events WHERE id = $1
`, last)
		id, err = store.LastID(ctx)
		require.NoError(t, err)
		require.Equal(t, last, id)

		exec(ctx, migrate, `
INSERT INTO cedrazeka_audit.events
    (scope, event_time, request_id, action, actor, auth, role, ip, channel, user_id, client, result)
SELECT 'default', event_time, request_id, action, actor, auth, role, ip, channel, user_id, client, result
FROM cedrazeka_audit.events CROSS JOIN generate_series(1, $2) WHERE id = $1
`, last, MaxLimit)
		id, err = store.LastID(ctx)
		require.NoError(t, err)
		rows, err = store.List(ctx, Filter{Limit: 2 * MaxLimit, Through: id})
		require.NoError(t, err)
		require.Len(t, rows, MaxLimit)
		rows, err = store.List(ctx, Filter{Through: id})
		require.NoError(t, err)
		require.Len(t, rows, DefaultLimit)
	})

	t.Run("service role permissions", func(t *testing.T) {
		service, err := pgx.Connect(ctx, dsn)
		require.NoError(t, err)
		defer func() { require.NoError(t, service.Close(context.Background())) }()
		for _, statement := range []string{
			"UPDATE cedrazeka_audit.events SET actor = 'x'",
			"DELETE FROM cedrazeka_audit.events",
			"TRUNCATE cedrazeka_audit.events",
			"INSERT INTO cedrazeka_audit.events (actor) VALUES ('x')",
			"ALTER TABLE cedrazeka_audit.events ADD COLUMN inactive TEXT",
			"CREATE TABLE cedrazeka_audit.unauthorized (id INT)",
			"DROP TABLE cedrazeka_audit.events",
		} {
			_, err := service.Exec(ctx, statement)
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr, statement)
			require.Equal(t, "42501", pgErr.Code, statement)
		}
		var count int64
		require.NoError(t, service.QueryRow(ctx, "SELECT count(*) FROM cedrazeka_audit.events WHERE scope = 'other'").Scan(&count))
		require.Zero(t, count)
		_, err = migrate.Exec(ctx, "DELETE FROM cedrazeka_audit.events WHERE scope = 'other'")
		require.NoError(t, err)
	})

	t.Run("a later append waits for the earlier commit", func(t *testing.T) {
		service, err := pgx.Connect(ctx, dsn)
		require.NoError(t, err)
		defer func() { require.NoError(t, service.Close(context.Background())) }()
		tx, err := service.Begin(ctx)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback(context.Background()) }()
		_, err = tx.Exec(ctx, `
SELECT cedrazeka_audit.append_event(now(), 'first', 'publish', 'sequential', 'oidc', 'admin',
                                  '::1', '', '', '', NULL, NULL, 0, false, 'success')
`)
		require.NoError(t, err)
		before, err := store.LastID(ctx)
		require.NoError(t, err)
		later := event
		later.Actor = "sequential"
		later.RequestID = "second"
		short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		require.ErrorIs(t, store.Append(short, later), context.DeadlineExceeded)
		during, err := store.LastID(ctx)
		require.NoError(t, err)
		require.Equal(t, before, during)

		require.NoError(t, tx.Commit(ctx))
		require.NoError(t, store.Append(ctx, later))
		through, err := store.LastID(ctx)
		require.NoError(t, err)
		rows, err := store.List(ctx, Filter{After: before, Through: through, Actor: later.Actor})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		require.Equal(t, "first", rows[0].RequestID)
		require.Equal(t, "second", rows[1].RequestID)
	})

	t.Run("cancelled calls", func(t *testing.T) {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		require.ErrorIs(t, store.Append(cancelled, event), context.Canceled)
		_, err := store.LastID(cancelled)
		require.ErrorIs(t, err, context.Canceled)
		_, err = store.List(cancelled, Filter{})
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("database outage and recovery", func(t *testing.T) {
		require.NoError(t, migrate.Close(ctx))
		exec(ctx, admin, "ALTER DATABASE "+name+" ALLOW_CONNECTIONS false")
		t.Cleanup(func() {
			restoreCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			exec(restoreCtx, admin, "ALTER DATABASE "+name+" ALLOW_CONNECTIONS true")
		})
		exec(ctx, admin, `
SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE datname = $1
`, name)
		// Lazy pool construction succeeds while no connection can be established.
		offline, err := NewPostgres(ctx, dsn)
		require.NoError(t, err)
		defer offline.Close()
		err = offline.Append(ctx, event)
		require.Error(t, err)
		require.NotContains(t, err.Error(), password)
		require.NotContains(t, err.Error(), event.Actor)
		_, err = store.LastID(ctx)
		require.Error(t, err)
		_, err = store.List(ctx, Filter{Through: 1})
		require.Error(t, err)
		exec(ctx, admin, "ALTER DATABASE "+name+" ALLOW_CONNECTIONS true")
		require.Eventually(t, func() bool {
			_, err := store.LastID(ctx)
			return err == nil
		}, 5*time.Second, 25*time.Millisecond)
		require.NoError(t, store.Append(ctx, event))
	})
}
