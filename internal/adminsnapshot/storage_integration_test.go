// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package adminsnapshot

import (
	"context"
	_ "embed"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/chstore"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

//go:embed storage_postgres_schema.sql
var testPostgresSnapshotSchema string

// The test requires empty disposable loopback databases. With a cluster
// configured, provision the same empty ClickHouse database on every replica.
func TestSnapshotStorageIntegration(t *testing.T) {
	pgDSN := os.Getenv("CEDRAZEKA_SNAPSHOT_TEST_POSTGRES")
	chDSN := os.Getenv("CEDRAZEKA_SNAPSHOT_TEST_CLICKHOUSE")
	if pgDSN == "" || chDSN == "" {
		t.Skip("set CEDRAZEKA_SNAPSHOT_TEST_POSTGRES and CEDRAZEKA_SNAPSHOT_TEST_CLICKHOUSE for disposable loopback databases")
	}
	pgAddress := requireSnapshotTestLoopback(t, pgDSN)
	require.Contains(t, []string{"postgres", "postgresql"}, pgAddress.Scheme)
	require.Empty(t, pgAddress.RawQuery)
	require.NotNil(t, pgAddress.User)
	chAddresses := strings.Split(chDSN, ",")
	for _, addr := range chAddresses {
		require.Equal(t, "tcp", requireSnapshotTestLoopback(t, addr).Scheme)
	}
	database := os.Getenv("CEDRAZEKA_SNAPSHOT_TEST_CLICKHOUSE_DATABASE")
	require.NotEmpty(t, database)
	cfg := configtypes.ClickHouseAnalytics{
		Enabled:            true,
		ClickHouseDSN:      chAddresses,
		ClickHouseDatabase: database,
		ClickHouseCluster:  os.Getenv("CEDRAZEKA_SNAPSHOT_TEST_CLICKHOUSE_CLUSTER"),
		Snapshots:          configtypes.SnapshotOptions{Enabled: true},
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	pg, err := pgx.Connect(ctx, pgDSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Close(context.Background()) })
	pgCleanup := func(query string) {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := pg.Exec(ctx, query)
			require.NoError(t, err)
		})
	}
	var schemaExists bool
	require.NoError(t, pg.QueryRow(ctx, "SELECT to_regnamespace('cedrazeka_snapshot') IS NOT NULL").Scan(&schemaExists))
	require.False(t, schemaExists, "use a dedicated empty PostgreSQL database")
	_, err = pg.Exec(ctx, "CREATE ROLE cedrazeka_snapshot_service NOLOGIN")
	require.NoError(t, err)
	pgCleanup("DROP ROLE cedrazeka_snapshot_service")
	_, err = pg.Exec(ctx, "CREATE ROLE snapshot_worker LOGIN PASSWORD 'local_test'")
	require.NoError(t, err)
	pgCleanup("DROP ROLE snapshot_worker")
	_, err = pg.Exec(ctx, "GRANT cedrazeka_snapshot_service TO snapshot_worker")
	require.NoError(t, err)
	_, err = pg.Exec(ctx, testPostgresSnapshotSchema)
	require.NoError(t, err)
	pgCleanup("DROP SCHEMA cedrazeka_snapshot CASCADE")
	cleanSnapshotTestClickHouse(t, ctx, cfg)
	prepareSnapshotTestEarlierSchema(t, ctx, cfg)
	workerAddress := *pgAddress
	workerAddress.User = url.UserPassword("snapshot_worker", "local_test")
	s, err := NewStorage(ctx, workerAddress.String(), cfg)
	require.NoError(t, err)
	t.Cleanup(s.Close)

	now := time.Now().UTC().Truncate(time.Microsecond)
	meta := Meta{
		ID: "connections", Kind: Connections, CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		NodesKnown: []string{"a", "b", "c"}, NodesResponded: []string{"a", "c"}, Partial: true,
	}
	require.NoError(t, s.WriteRows(ctx, meta, "a", []Row{
		{Key: "client2", User: "u", Labels: map[string]string{"segment": "paid"}, Channels: []string{"chat:other", "chat:one"}},
		{Key: "client1", User: "u", Channels: []string{"chat:one"}},
	}))
	require.NoError(t, s.WriteRows(ctx, meta, "b", []Row{{Key: "hidden", User: "u", Channels: []string{"chat:one"}}}))
	require.NoError(t, s.WriteRows(ctx, meta, "c", []Row{{Key: "client3", User: "u'", Channels: []string{"chat:one"}}}))
	require.NoError(t, s.Save(ctx, meta))
	gotMeta, err := s.Get(ctx, meta.ID)
	require.NoError(t, err)
	require.Equal(t, meta, gotMeta)

	channel := meta
	channel.ID = "channels"
	channel.Kind = Channels
	require.NoError(t, s.WriteRows(ctx, channel, "a", []Row{{Key: "chat:one", NumClients: 2}}))
	require.NoError(t, s.Save(ctx, channel))
	// Pair ordering keeps records with matching creation times on later pages.
	list, err := s.List(ctx, time.Time{}, "", 1)
	require.NoError(t, err)
	require.Equal(t, []Meta{meta}, list)
	list, err = s.List(ctx, list[0].CreatedAt, list[0].ID, 1)
	require.NoError(t, err)
	require.Equal(t, []Meta{channel}, list)

	rows, err := s.Rows(ctx, meta, Page{Limit: 1})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "client1", rows[0].Key)
	next, err := s.Rows(ctx, meta, Page{AfterNode: rows[0].Node, AfterKey: rows[0].Key, Limit: 5, User: "u", Channel: "chat:one"})
	require.NoError(t, err)
	require.Len(t, next, 1)
	require.Equal(t, "client2", next[0].Key)
	require.Equal(t, map[string]string{"segment": "paid"}, next[0].Labels)
	rows, err = s.Rows(ctx, meta, Page{Limit: 5, User: "u'", Channel: "chat:one"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "c", rows[0].Node)
	rows, err = s.Rows(ctx, meta, Page{Limit: 5, Channel: "chat:one"})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	rows, err = s.Rows(ctx, channel, Page{Limit: 5, Channel: "chat:one"})
	require.NoError(t, err)
	require.Equal(t, []Row{{Node: "a", Key: "chat:one", NumClients: 2}}, rows)
	if len(chAddresses) > 1 {
		alternate := cfg
		// Read through the other cluster coordinator with already provisioned tables.
		alternate.ClickHouseDSN = []string{chAddresses[1], chAddresses[0]}
		alternate.SkipSchemaInitialization = true
		alternate.SkipPingOnStart = true
		other, err := NewStorage(ctx, workerAddress.String(), alternate)
		require.NoError(t, err)
		defer other.Close()
		rows, err = other.Rows(ctx, meta, Page{Limit: 5, Channel: "chat:one"})
		require.NoError(t, err)
		require.Len(t, rows, 3)
	}

	expired := meta
	expired.ID = "expired"
	expired.CreatedAt = now.Add(-time.Hour)
	expired.ExpiresAt = now.Add(-time.Minute)
	require.NoError(t, s.WriteRows(ctx, expired, "a", []Row{{Key: "old"}}))
	require.NoError(t, s.Save(ctx, expired))
	_, err = s.Get(ctx, expired.ID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.Rows(ctx, expired, Page{Limit: 5})
	require.ErrorIs(t, err, ErrNotFound)
	expired.ExpiresAt = now.Add(time.Hour)
	rows, err = s.Rows(ctx, expired, Page{Limit: 5})
	require.NoError(t, err)
	require.Empty(t, rows, "ClickHouse independently hides expired rows")
	if cfg.ClickHouseCluster == "" {
		// Normal MergeTree maintenance can remove an expired part after a delay.
		// Trigger a merge explicitly so physical deletion can be checked immediately.
		require.NoError(t, s.ch.Exec(ctx, "OPTIMIZE TABLE "+s.tables.connections+" FINAL"))
		var remaining uint64
		require.NoError(t, s.ch.QueryRow(ctx, "SELECT count() FROM "+s.tables.connections+
			" WHERE snapshot_id = ?", expired.ID).Scan(&remaining))
		require.Zero(t, remaining, "ClickHouse TTL physically deletes expired rows")
	}
	require.NoError(t, s.cleanupExpired(ctx))
	var count int
	require.NoError(t, pg.QueryRow(ctx, "SELECT count(*) FROM cedrazeka_snapshot.snapshots WHERE snapshot_id = 'expired'").Scan(&count))
	require.Zero(t, count)
	tag, err := s.pool.Exec(ctx, "DELETE FROM cedrazeka_snapshot.snapshots WHERE snapshot_id = 'connections'")
	require.NoError(t, err)
	require.Zero(t, tag.RowsAffected(), "snapshot service role may delete only expired metadata")
	_, err = s.pool.Exec(ctx, "UPDATE cedrazeka_snapshot.snapshots SET partial = false")
	require.Error(t, err)
}

func prepareSnapshotTestEarlierSchema(t *testing.T, ctx context.Context, cfg configtypes.ClickHouseAnalytics) {
	t.Helper()
	ch, _, err := openSnapshotClickHouse(ctx, cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, ch.Close()) }()

	database, err := cfg.DatabaseName()
	require.NoError(t, err)
	unmanaged := cfg
	unmanaged.SkipSchemaInitialization = true
	unmanaged.SkipPingOnStart = true
	tables := []string{snapshotConnectionsTable}
	if cfg.ClickHouseCluster != "" {
		tables = []string{snapshotConnectionsTable + "_distributed", snapshotConnectionsTable}
	}
	for _, table := range tables {
		// Remove the column only in the dedicated test database.
		ddl := "ALTER TABLE `" + database + "`." + table + snapshotOnCluster(cfg.ClickHouseCluster) + " DROP COLUMN labels"
		require.NoError(t, ch.Exec(ctx, ddl))
		unexpected, _, err := openSnapshotClickHouse(ctx, unmanaged)
		if unexpected != nil {
			_ = unexpected.Close()
		}
		require.ErrorContains(t, err, table+".labels requires Map(String, String)")
	}
}

func requireSnapshotTestLoopback(t *testing.T, address string) *url.URL {
	t.Helper()
	u, err := url.Parse(address)
	require.NoError(t, err)
	require.Contains(t, []string{"localhost", "127.0.0.1", "::1"}, u.Hostname())
	return u
}

func cleanSnapshotTestClickHouse(t *testing.T, ctx context.Context, cfg configtypes.ClickHouseAnalytics) {
	t.Helper()
	require.NoError(t, cfg.ValidateSnapshots())
	database, err := cfg.DatabaseName()
	require.NoError(t, err)
	cfg.ClickHouseDatabase = database
	cfg.SkipPingOnStart = true
	names := []string{"snapshot_connections_distributed", "snapshot_channels_distributed", "snapshot_connections", "snapshot_channels"}
	for _, address := range cfg.ClickHouseDSN {
		only := cfg
		only.ClickHouseDSN = []string{address}
		ch, err := chstore.Open(ctx, only)
		require.NoError(t, err)
		var count uint64
		err = ch.QueryRow(ctx, "SELECT count() FROM system.tables WHERE database = ? AND has(?, name)", cfg.ClickHouseDatabase, names).Scan(&count)
		require.NoError(t, ch.Close())
		require.NoError(t, err)
		require.Zero(t, count, "use a dedicated empty ClickHouse database")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		ch, err := chstore.Open(ctx, cfg)
		require.NoError(t, err)
		defer func() { require.NoError(t, ch.Close()) }()
		for _, name := range names {
			query := "DROP TABLE IF EXISTS `" + cfg.ClickHouseDatabase + "`." + name
			if cfg.ClickHouseCluster != "" {
				query += " ON CLUSTER `" + cfg.ClickHouseCluster + "`"
			}
			require.NoError(t, ch.Exec(ctx, query+" SYNC"))
		}
	})
}
