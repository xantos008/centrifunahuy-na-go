// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package analytics_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/adminsnapshot"
	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func testAnalyticsDSNs(t *testing.T) []string {
	t.Helper()
	raw := os.Getenv("CEDRAZEKA_ANALYTICS_TEST_CLICKHOUSE")
	if raw == "" {
		t.Skip("run bash test/analytics/run.sh for disposable loopback databases")
	}
	dsns := strings.Split(raw, ",")
	for _, dsn := range dsns {
		testLoopbackURL(t, dsn, "tcp")
	}
	return dsns
}

func testLoopbackURL(t *testing.T, dsn, scheme string) *url.URL {
	t.Helper()
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Equal(t, scheme, u.Scheme)
	require.Contains(t, []string{"127.0.0.1", "::1", "localhost"}, u.Hostname())
	return u
}

func testClickHouse(t *testing.T, dsn string) driver.Conn {
	t.Helper()
	address := testLoopbackURL(t, dsn, "tcp")
	require.Empty(t, address.RawQuery)
	options, err := clickhouse.ParseDSN(dsn)
	require.NoError(t, err)
	conn, err := clickhouse.Open(options)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return conn
}

func testAnalyticsContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func provisionAnalyticsDB(t *testing.T, ctx context.Context, conn driver.Conn, cluster string) string {
	t.Helper()
	db := "analytics_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	require.NoError(t, conn.Exec(ctx, "CREATE DATABASE "+db+clusterClause(cluster)))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		require.NoError(t, conn.Exec(ctx, "DROP DATABASE "+db+clusterClause(cluster)+" SYNC"))
	})
	return db
}

func clusterClause(cluster string) string {
	if cluster == "" {
		return ""
	}
	return " ON CLUSTER `" + cluster + "`"
}

func testAnalyticsConfig(dsns []string, database, cluster string) configtypes.ClickHouseAnalytics {
	return configtypes.ClickHouseAnalytics{
		Enabled: true, ClickHouseDSN: dsns, ClickHouseDatabase: database, ClickHouseCluster: cluster,
	}
}

func testOpenAnalytics(t *testing.T, ctx context.Context, cfg configtypes.ClickHouseAnalytics) *analytics.Store {
	t.Helper()
	store, err := analytics.Open(ctx, cfg)
	require.NoError(t, err)
	require.NotNil(t, store)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	return store
}

func unavailableNativeDSN(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	require.NoError(t, listener.Close())
	return "tcp://local_user:local_password@" + addr
}

func TestAnalyticsStartupSwitchesDuringOutage(t *testing.T) {
	dsn := unavailableNativeDSN(t)
	for _, export := range []bool{false, true} {
		for _, skipPing := range []bool{false, true} {
			for _, skipSchema := range []bool{false, true} {
				t.Run(fmt.Sprintf("export=%t/skip_ping=%t/skip_schema=%t", export, skipPing, skipSchema), func(t *testing.T) {
					ctx := testAnalyticsContext(t)
					cfg := testAnalyticsConfig([]string{dsn}, "analytics_test", "")
					cfg.Export.Connections.Enabled = export
					cfg.SkipPingOnStart = skipPing
					cfg.SkipSchemaInitialization = skipSchema
					if !export && skipPing {
						store, err := analytics.Open(ctx, cfg)
						require.NoError(t, err)
						if store != nil {
							require.NoError(t, store.Close())
						}
						return
					}
					store, err := analytics.Open(ctx, cfg)
					require.Error(t, err)
					require.Nil(t, store)
					require.NotContains(t, err.Error(), "local_user")
					require.NotContains(t, err.Error(), "local_password")
					require.NotContains(t, err.Error(), dsn)
				})
			}
		}
	}
}

func TestAnalyticsNativeTLSAndDatabaseSelection(t *testing.T) {
	dsns := testAnalyticsDSNs(t)
	ctx := testAnalyticsContext(t)
	admin := testClickHouse(t, dsns[0])
	fallback := provisionAnalyticsDB(t, ctx, admin, "")
	explicit := provisionAnalyticsDB(t, ctx, admin, "")

	cfg := testAnalyticsConfig([]string{dsns[0] + "/" + fallback}, "", "")
	cfg.Export.Subscriptions.Enabled = true
	testOpenAnalytics(t, ctx, cfg)
	require.Equal(t, map[string]string{"subscriptions": "MergeTree"}, exportEngines(t, ctx, admin, fallback))

	cfg.ClickHouseDatabase = explicit
	cfg.Export.Subscriptions.Enabled = false
	cfg.Export.Publications.Enabled = true
	testOpenAnalytics(t, ctx, cfg)
	require.Equal(t, map[string]string{"publications": "MergeTree"}, exportEngines(t, ctx, admin, explicit))
	require.Equal(t, map[string]string{"subscriptions": "MergeTree"}, exportEngines(t, ctx, admin, fallback))

	dsn := os.Getenv("CEDRAZEKA_ANALYTICS_TEST_TLS_DSN")
	ca := os.Getenv("CEDRAZEKA_ANALYTICS_TEST_TLS_CA")
	require.NotEmpty(t, dsn)
	require.NotEmpty(t, ca)
	testLoopbackURL(t, dsn, "tcp")
	cfg.ClickHouseDSN = []string{dsn}
	cfg.TLS = configtypes.TLSConfig{Enabled: true, ServerCAPem: configtypes.PEMData(ca)}
	cfg.SkipSchemaInitialization = true
	tlsStore := testOpenAnalytics(t, ctx, cfg)
	projector, err := analytics.NewProjector(cfg, nil, nil)
	require.NoError(t, err)
	row, ok := projector.ProjectPublication(analytics.PublicationEvent{UID: "native_tls", Time: time.Now()})
	require.True(t, ok)
	require.NoError(t, tlsStore.WriteBatch(ctx, []analytics.Row{row}))
	var uid string
	require.NoError(t, admin.QueryRow(ctx, "SELECT uid FROM "+explicit+".publications").Scan(&uid))
	require.Equal(t, "native_tls", uid)

	cfg.TLS.ServerName = "wrong.test"
	store, err := analytics.Open(ctx, cfg)
	require.ErrorContains(t, err, "ping native ClickHouse address 1")
	require.Nil(t, store)
	require.NotContains(t, err.Error(), ca)
}

func TestAnalyticsPingChecksEveryClusterAddress(t *testing.T) {
	dsns := testAnalyticsDSNs(t)
	cluster := os.Getenv("CEDRAZEKA_ANALYTICS_TEST_CLUSTER")
	require.NotEmpty(t, cluster)
	unavailable := testLoopbackURL(t, unavailableNativeDSN(t), "tcp")
	unavailable.User = nil
	cfg := testAnalyticsConfig([]string{dsns[0], unavailable.String()}, "default", cluster)
	store, err := analytics.Open(testAnalyticsContext(t), cfg)
	require.ErrorContains(t, err, "ping native ClickHouse address 2")
	require.Nil(t, store)
}

func exportEngines(t *testing.T, ctx context.Context, conn driver.Conn, db string) map[string]string {
	t.Helper()
	rows, err := conn.Query(ctx, "SELECT name, engine FROM system.tables WHERE database = ?", db)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	engines := make(map[string]string)
	for rows.Next() {
		var table, engine string
		require.NoError(t, rows.Scan(&table, &engine))
		if table == "analytics_schema_versions" {
			continue
		}
		engines[table] = engine
	}
	require.NoError(t, rows.Err())
	return engines
}

func enableAllExports(cfg *configtypes.ClickHouseAnalytics) {
	cfg.Export.Connections.Enabled = true
	cfg.Export.Subscriptions.Enabled = true
	cfg.Export.Operations.Enabled = true
	cfg.Export.Publications.Enabled = true
	cfg.Export.Notifications.Enabled = true
}

func testAnalyticsTopologies(t *testing.T, check func(*testing.T, []string, string)) {
	t.Helper()
	dsns := testAnalyticsDSNs(t)
	t.Run("standalone", func(t *testing.T) { check(t, dsns[:1], "") })
	t.Run("cluster", func(t *testing.T) {
		cluster := os.Getenv("CEDRAZEKA_ANALYTICS_TEST_CLUSTER")
		require.Regexp(t, "^[a-z][a-z0-9_]*$", cluster)
		require.Len(t, dsns, 2)
		check(t, dsns, cluster)
	})
}

func TestAnalyticsFreshSchema(t *testing.T) {
	testAnalyticsTopologies(t, func(t *testing.T, dsns []string, cluster string) {
		ctx := testAnalyticsContext(t)
		admin := testClickHouse(t, dsns[0])
		db := provisionAnalyticsDB(t, ctx, admin, cluster)
		cfg := testAnalyticsConfig(dsns, db, cluster)
		enableAllExports(&cfg)
		cfg.Export.Notifications.TTL = "2 HOUR"
		testOpenAnalytics(t, ctx, cfg)

		want := map[string]string{}
		for _, kind := range cfg.Export.EnabledKinds() {
			want[kind] = "MergeTree"
			if cluster != "" {
				want[kind] = "ReplicatedMergeTree"
				want[kind+"_distributed"] = "Distributed"
			}
		}
		for _, dsn := range dsns {
			conn := testClickHouse(t, dsn)
			require.Equal(t, want, exportEngines(t, ctx, conn, db))
			var partition, create string
			require.NoError(t, conn.QueryRow(ctx, "SELECT partition_key, create_table_query FROM system.tables WHERE database = ? AND name = 'notifications'", db).Scan(&partition, &create))
			require.Equal(t, "toYYYYMMDD(time)", partition)
			require.Contains(t, create, "TTL time + toIntervalHour(2)")
		}

		projector, err := analytics.NewProjector(cfg, nil, nil)
		require.NoError(t, err)
		store := testOpenAnalytics(t, ctx, cfg)
		row, ok := projector.ProjectPublication(analytics.PublicationEvent{UID: "write_across_shards", Channel: "chat:one", Time: time.Now()})
		require.True(t, ok)
		require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
		table := db + ".publications"
		if cluster != "" {
			table += "_distributed"
			admin = testClickHouse(t, dsns[1])
		}
		var uid string
		require.NoError(t, admin.QueryRow(ctx, "SELECT uid FROM "+table).Scan(&uid))
		require.Equal(t, "write_across_shards", uid)
	})
}

func TestAnalyticsLegacySchemaMigration(t *testing.T) {
	testAnalyticsTopologies(t, func(t *testing.T, dsns []string, cluster string) {
		ctx := testAnalyticsContext(t)
		admin := testClickHouse(t, dsns[0])
		db := provisionAnalyticsDB(t, ctx, admin, cluster)
		cfg := testAnalyticsConfig(dsns, db, cluster)
		cfg.Export.Connections.Enabled = true
		cfg.Export.Subscriptions.Enabled = true
		cfg.Export.Operations.Enabled = true
		cfg.Export.Publications.Enabled = true
		legacy := map[string]string{
			"connections":   "client String, user String, name String, version String, transport String, headers Map(String, Array(String)), metadata Map(String, Array(String)), time DateTime",
			"subscriptions": "client String, user String, channels Array(String), time DateTime",
			"operations":    "client String, user String, op String, channel String, method String, error UInt32, disconnect UInt32, duration UInt64, time DateTime",
			"publications":  "uid String, channel String, source String, size UInt64, client String, user String, time DateTime",
		}
		for name, columns := range legacy {
			table := db + "." + name
			engine := "MergeTree"
			if cluster != "" {
				engine = "ReplicatedMergeTree('/clickhouse/tables/{shard}/" + table + "', '{replica}')"
			}
			require.NoError(t, admin.Exec(ctx, "CREATE TABLE "+table+clusterClause(cluster)+" ("+columns+") ENGINE = "+engine+" ORDER BY time"))
			if cluster != "" {
				require.NoError(t, admin.Exec(ctx, "CREATE TABLE "+table+"_distributed"+clusterClause(cluster)+" AS "+table+
					" ENGINE = Distributed("+cluster+", "+db+", "+name+", rand())"))
			}
		}
		table := db + ".subscriptions"
		require.NoError(t, admin.Exec(ctx, "INSERT INTO "+table+" (client, user, channels, time) VALUES ('old', 'u', ['chat:one','news:two'], now())"))

		cfg.SkipSchemaInitialization = true
		store, err := analytics.Open(ctx, cfg)
		require.ErrorContains(t, err, "ADD COLUMN IF NOT EXISTS")
		require.Nil(t, store)
		for kind := range legacy {
			require.ErrorContains(t, err, "`"+db+"`."+kind+" ")
			if cluster != "" {
				require.ErrorContains(t, err, "`"+db+"`."+kind+"_distributed ")
			}
		}
		cfg.SkipSchemaInitialization = false
		testOpenAnalytics(t, ctx, cfg)
		testOpenAnalytics(t, ctx, cfg)
		cfg.SkipSchemaInitialization = true
		testOpenAnalytics(t, ctx, cfg)

		for _, dsn := range dsns {
			conn := testClickHouse(t, dsn)
			if cluster != "" {
				table = db + ".subscriptions_distributed"
			}
			var channels []string
			var channel, namespace, scope string
			require.NoError(t, conn.QueryRow(ctx, "SELECT channels, channel, namespace, scope FROM "+table+" WHERE client = 'old'").Scan(&channels, &channel, &namespace, &scope))
			require.Equal(t, []string{"chat:one", "news:two"}, channels)
			require.Empty(t, channel)
			require.Empty(t, namespace)
			require.Equal(t, "default", scope)
		}
		projector, err := analytics.NewProjector(cfg, func(string) string { return "chat" }, nil)
		require.NoError(t, err)
		newRow, ok := projector.ProjectSubscription(analytics.SubscriptionEvent{Client: "new", User: "u", Channel: "chat:one", Time: time.Now()})
		require.True(t, ok)
		require.NoError(t, testOpenAnalytics(t, ctx, cfg).WriteBatch(ctx, []analytics.Row{newRow}))
		var channels []string
		var channel, namespace string
		require.NoError(t, admin.QueryRow(ctx, "SELECT channels, channel, namespace FROM "+table+" WHERE client = 'new'").Scan(&channels, &channel, &namespace))
		require.Empty(t, channels)
		require.Equal(t, "chat:one", channel)
		require.Equal(t, "chat", namespace)
	})
}

func TestAnalyticsRestrictedAccountAndDeploymentIsolation(t *testing.T) {
	dsns := testAnalyticsDSNs(t)
	ctx := testAnalyticsContext(t)
	admin := testClickHouse(t, dsns[0])
	first := provisionAnalyticsDB(t, ctx, admin, "")
	second := provisionAnalyticsDB(t, ctx, admin, "")
	cfg := testAnalyticsConfig(dsns[:1], first, "")
	cfg.Export.Publications.Enabled = true
	testOpenAnalytics(t, ctx, cfg)
	otherCfg := cfg
	otherCfg.ClickHouseDatabase = second
	testOpenAnalytics(t, ctx, otherCfg)

	firstDSN := grantAnalyticsWriter(t, ctx, admin, dsns[0], first)
	secondDSN := grantAnalyticsWriter(t, ctx, admin, dsns[0], second)
	cfg.ClickHouseDSN = []string{firstDSN}
	otherCfg.ClickHouseDSN = []string{secondDSN}
	cfg.SkipSchemaInitialization = true
	otherCfg.SkipSchemaInitialization = true
	writer := testOpenAnalytics(t, ctx, cfg)
	other := testOpenAnalytics(t, ctx, otherCfg)
	projector, err := analytics.NewProjector(cfg, nil, nil)
	require.NoError(t, err)
	for uid, store := range map[string]*analytics.Store{"first": writer, "second": other} {
		row, ok := projector.ProjectPublication(analytics.PublicationEvent{UID: uid, Channel: "same_channel", Time: time.Now()})
		require.True(t, ok)
		require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
	}

	for _, worker := range []struct {
		dsn, own, denied, uid string
	}{
		{firstDSN, first, second, "first"},
		{secondDSN, second, first, "second"},
	} {
		restricted := testClickHouse(t, worker.dsn)
		var uid string
		var count uint64
		require.NoError(t, restricted.QueryRow(ctx, "SELECT any(uid), count() FROM "+worker.own+".publications").Scan(&uid, &count))
		require.Equal(t, worker.uid, uid)
		require.Equal(t, uint64(1), count)
		requireClickHouseDenied(t, restricted.QueryRow(ctx, "SELECT uid FROM "+worker.denied+".publications").Scan(&uid))
		requireClickHouseDenied(t, restricted.Exec(ctx, "INSERT INTO "+worker.denied+".publications (uid, time) VALUES ('cross_db', now())"))
		requireClickHouseDenied(t, restricted.Exec(ctx, "ALTER TABLE "+worker.own+".publications ADD COLUMN denied String"))
	}
	cfg.ClickHouseDatabase = second
	store, err := analytics.Open(ctx, cfg)
	require.Error(t, err, "preprovisioned mode must validate using runtime credentials")
	require.Nil(t, store)
}

func requireClickHouseDenied(t *testing.T, err error) {
	t.Helper()
	var exception *clickhouse.Exception
	require.ErrorAs(t, err, &exception)
	require.EqualValues(t, 497, exception.Code)
}

func grantAnalyticsWriter(t *testing.T, ctx context.Context, admin driver.Conn, dsn, database string) string {
	t.Helper()
	user := "analytics_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	const password = "local_test"
	require.NoError(t, admin.Exec(ctx, "CREATE USER "+user+" IDENTIFIED WITH sha256_password BY '"+password+"'"))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, admin.Exec(ctx, "DROP USER "+user))
	})
	require.NoError(t, admin.Exec(ctx, "GRANT SELECT, INSERT ON "+database+".publications TO "+user))
	workerDSN := testLoopbackURL(t, dsn, "tcp")
	workerDSN.User = url.UserPassword(user, password)
	return workerDSN.String()
}

func TestAnalyticsRetention(t *testing.T) {
	dsns := testAnalyticsDSNs(t)
	ctx := testAnalyticsContext(t)
	admin := testClickHouse(t, dsns[0])
	db := provisionAnalyticsDB(t, ctx, admin, "")
	cfg := testAnalyticsConfig(dsns[:1], db, "")
	cfg.Export.Publications.Enabled = true
	cfg.Export.Publications.TTL = "1 HOUR"
	store := testOpenAnalytics(t, ctx, cfg)
	projector, err := analytics.NewProjector(cfg, nil, nil)
	require.NoError(t, err)
	now := time.Now().UTC()
	var rows []analytics.Row
	for uid, at := range map[string]time.Time{"expired": now.Add(-2 * time.Hour), "current": now} {
		row, ok := projector.ProjectPublication(analytics.PublicationEvent{UID: uid, Time: at})
		require.True(t, ok)
		rows = append(rows, row)
	}
	require.NoError(t, store.WriteBatch(ctx, rows))
	require.NoError(t, admin.Exec(ctx, "OPTIMIZE TABLE "+db+".publications FINAL"))
	var uid string
	var count uint64
	require.NoError(t, admin.QueryRow(ctx, "SELECT any(uid), count() FROM "+db+".publications").Scan(&uid, &count))
	require.Equal(t, "current", uid)
	require.Equal(t, uint64(1), count)
}

func TestAnalyticsRejectsFutureSchemaVersion(t *testing.T) {
	testAnalyticsTopologies(t, func(t *testing.T, dsns []string, cluster string) {
		ctx := testAnalyticsContext(t)
		admin := testClickHouse(t, dsns[0])
		db := provisionAnalyticsDB(t, ctx, admin, cluster)
		cfg := testAnalyticsConfig(dsns, db, cluster)
		cfg.Export.Connections.Enabled = true
		testOpenAnalytics(t, ctx, cfg)
		ledger := db + ".analytics_schema_versions"
		require.NoError(t, admin.Exec(ctx, "INSERT INTO "+ledger+" (kind, version) VALUES ('connections', 2)"))
		if cluster != "" {
			other := testClickHouse(t, dsns[1])
			require.NoError(t, other.Exec(ctx, "SYSTEM SYNC REPLICA "+ledger))
			cfg.ClickHouseDSN = []string{dsns[1], dsns[0]}
		}
		store, err := analytics.Open(ctx, cfg)
		require.ErrorContains(t, err, "requires a newer server")
		require.Nil(t, store)
	})
}

func TestAnalyticsSnapshotStorageCoexistence(t *testing.T) {
	testAnalyticsTopologies(t, func(t *testing.T, dsns []string, cluster string) {
		ctx := testAnalyticsContext(t)
		admin := testClickHouse(t, dsns[0])
		db := provisionAnalyticsDB(t, ctx, admin, cluster)
		cfg := testAnalyticsConfig(dsns, db, cluster)
		cfg.Snapshots.Enabled = true
		pgDSN := os.Getenv("CEDRAZEKA_ANALYTICS_TEST_POSTGRES")
		testLoopbackURL(t, pgDSN, "postgres")
		snapshots, err := adminsnapshot.NewStorage(ctx, pgDSN, cfg)
		require.NoError(t, err)
		t.Cleanup(snapshots.Close)
		tables := exportEngines(t, ctx, admin, db)
		require.Contains(t, tables, "snapshot_connections")
		require.Contains(t, tables, "snapshot_channels")
		require.NotContains(t, tables, "connections")

		cfg.Export.Connections.Enabled = true
		testOpenAnalytics(t, ctx, cfg)
		tables = exportEngines(t, ctx, admin, db)
		require.Contains(t, tables, "connections")
		now := time.Now().UTC().Truncate(time.Microsecond)
		meta := adminsnapshot.Meta{ID: uuid.NewString(), Kind: adminsnapshot.Connections, CreatedAt: now,
			ExpiresAt: now.Add(time.Hour), NodesKnown: []string{"node"}, NodesResponded: []string{"node"}}
		require.NoError(t, snapshots.WriteRows(ctx, meta, "node", []adminsnapshot.Row{{Key: "snapshot_client"}}))
		require.NoError(t, snapshots.Save(ctx, meta))
		rows, err := snapshots.Rows(ctx, meta, adminsnapshot.Page{Limit: 5})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "snapshot_client", rows[0].Key)
	})
}

func TestAnalyticsProjectedPrivacyReachesStorage(t *testing.T) {
	dsns := testAnalyticsDSNs(t)
	ctx := testAnalyticsContext(t)
	admin := testClickHouse(t, dsns[0])
	db := provisionAnalyticsDB(t, ctx, admin, "")
	cfg := testAnalyticsConfig(dsns[:1], db, "")
	enableAllExports(&cfg)
	cfg.SuppressFields = []string{"client", "user", "device_id"}
	cfg.Export.Connections.ExportUsers = []string{"approved"}
	cfg.Export.Connections.HTTPHeaders = []string{"USER-AGENT", "Authorization", "X-Allow"}
	cfg.Export.Connections.GRPCMetadata = []string{"x-region", "authorization", "session-bin"}
	cfg.Export.Subscriptions.ExportUsers = []string{"approved"}
	cfg.Export.Operations.ExportUsers = []string{"approved"}
	cfg.Export.Publications.ExportChannels = []string{"chat:allowed"}
	store := testOpenAnalytics(t, ctx, cfg)
	projector, err := analytics.NewProjector(cfg, func(channel string) string {
		ns, _, _ := strings.Cut(channel, ":")
		return ns
	}, func(method string) string {
		ns, _, _ := strings.Cut(method, "/")
		return ns
	})
	require.NoError(t, err)

	now := time.Now().UTC().Truncate(time.Second)
	connection := analytics.ConnectionEvent{
		Client: "private_client", User: "approved", Name: "sdk", Transport: "websocket", Time: now,
		Headers: http.Header{
			"User-Agent":    {"sdk"},
			"X-Allow":       {"Bearer synthetic-token", "safe"},
			"Authorization": {"private_authorization"},
			"X-Unlisted":    {"private_header"},
		},
		Metadata: map[string][]string{
			"x-region":      {"west", "east"},
			"authorization": {"private_grpc_auth"},
			"session-bin":   {"private_session"},
			"X-Region":      {"uppercase_metadata"},
			"x-unlisted":    {"private_metadata"},
		},
		Labels: map[string]string{"region": "west", "token": "private_label"},
	}
	row, accepted := projector.ProjectConnection(connection)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
	grpcConnection := connection
	grpcConnection.Transport = "uni_grpc"
	row, accepted = projector.ProjectConnection(grpcConnection)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
	connection.User = "denied"
	_, accepted = projector.ProjectConnection(connection)
	require.False(t, accepted)

	subscription := analytics.SubscriptionEvent{Client: "private_client", User: "approved", Channel: "chat:allowed", Time: now}
	row, accepted = projector.ProjectSubscription(subscription)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
	subscription.User = "denied"
	_, accepted = projector.ProjectSubscription(subscription)
	require.False(t, accepted)

	operation := analytics.OperationEvent{Client: "private_client", User: "approved", Op: "rpc", Method: "chat/send", Time: now}
	row, accepted = projector.ProjectOperation(operation)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
	operation.User = "denied"
	_, accepted = projector.ProjectOperation(operation)
	require.False(t, accepted)

	publication := analytics.PublicationEvent{UID: "pub", Client: "private_client", User: "approved", Channel: "chat:allowed", Time: now}
	row, accepted = projector.ProjectPublication(publication)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
	publication.Channel = "chat:denied"
	_, accepted = projector.ProjectPublication(publication)
	require.False(t, accepted)

	notification := analytics.NotificationEvent{UID: "notification", User: "private_user", DeviceID: "private_device", Status: "failed", ErrorCode: "invalid-token", Time: now}
	row, accepted = projector.ProjectNotification(notification)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))

	var client, user, scope string
	var headers, metadata map[string][]string
	var labels map[string]string
	require.NoError(t, admin.QueryRow(ctx, "SELECT client, user, headers, metadata, labels, scope FROM "+db+".connections WHERE transport = ?", "websocket").
		Scan(&client, &user, &headers, &metadata, &labels, &scope))
	require.Empty(t, client)
	require.Empty(t, user)
	require.Equal(t, "default", scope)
	require.Equal(t, map[string][]string{"user-agent": {"sdk"}, "x-allow": {"safe"}}, headers)
	require.Empty(t, metadata)
	require.Equal(t, map[string]string{"region": "west"}, labels)
	require.NoError(t, admin.QueryRow(ctx, "SELECT headers, metadata FROM "+db+".connections WHERE transport = ?", "uni_grpc").
		Scan(&headers, &metadata))
	require.Empty(t, headers)
	require.Equal(t, map[string][]string{"x-region": {"west", "east"}}, metadata)
	for _, table := range []string{"subscriptions", "operations", "publications"} {
		var namespace string
		require.NoError(t, admin.QueryRow(ctx, "SELECT client, user, namespace, scope FROM "+db+"."+table).
			Scan(&client, &user, &namespace, &scope))
		require.Empty(t, client)
		require.Empty(t, user)
		require.Equal(t, "chat", namespace)
		require.Equal(t, "default", scope)
	}
	var device, errorMessage, errorCode string
	require.NoError(t, admin.QueryRow(ctx, "SELECT user, device_id, error_message, error_code FROM "+db+".notifications").
		Scan(&user, &device, &errorMessage, &errorCode))
	require.Empty(t, user)
	require.Empty(t, device)
	require.Empty(t, errorMessage)
	require.Equal(t, "invalid-token", errorCode)

	cfg.SuppressFields = nil
	cfg.Export.Connections.ExportUsers = nil
	cfg.Export.Connections.HTTPHeaders = nil
	cfg.Export.Connections.GRPCMetadata = nil
	cfg.Export.Subscriptions.ExportUsers = nil
	cfg.Export.Operations.ExportUsers = nil
	cfg.Export.Publications.ExportChannels = nil
	unfiltered, err := analytics.NewProjector(cfg, nil, nil)
	require.NoError(t, err)
	row, accepted = unfiltered.ProjectConnection(connection)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
	row, accepted = unfiltered.ProjectSubscription(subscription)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
	row, accepted = unfiltered.ProjectOperation(operation)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
	row, accepted = unfiltered.ProjectPublication(publication)
	require.True(t, accepted)
	require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))

	for table, want := range map[string]uint64{"connections": 3, "subscriptions": 2, "operations": 2, "publications": 2} {
		var count uint64
		require.NoError(t, admin.QueryRow(ctx, "SELECT count() FROM "+db+"."+table).Scan(&count))
		require.Equal(t, want, count)
	}
	require.NoError(t, admin.QueryRow(ctx, "SELECT client, headers, metadata FROM "+db+".connections WHERE user = 'denied'").
		Scan(&client, &headers, &metadata))
	require.Equal(t, "private_client", client)
	require.Empty(t, headers)
	require.Empty(t, metadata)
}
