// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package analytics_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
)

func TestAnalyticsDashboardAggregates(t *testing.T) {
	testAnalyticsTopologies(t, func(t *testing.T, dsns []string, cluster string) {
		ctx := testAnalyticsContext(t)
		first := testClickHouse(t, dsns[0])
		second := first
		if cluster != "" {
			second = testClickHouse(t, dsns[1])
		}
		db := provisionAnalyticsDB(t, ctx, first, cluster)
		cfg := testAnalyticsConfig(dsns, db, cluster)
		cfg.Export.Operations.Enabled = true
		cfg.Export.Operations.TTL = "1 HOUR"
		store := testOpenAnalytics(t, ctx, cfg)
		local := db + ".operations"
		read := local
		if cluster != "" {
			read += "_distributed"
		}

		// Hold parts in place so the old row and each independently inserted
		// batch survive long enough to exercise the reads.
		for _, conn := range []driver.Conn{first, second} {
			require.NoError(t, conn.Exec(ctx, "SYSTEM STOP MERGES "+local))
		}
		if cluster == "" {
			// Model an existing data part from before the projection migration.
			require.NoError(t, first.Exec(ctx, "ALTER TABLE "+local+" DROP PROJECTION analytics_operation_counts"))
		}
		now := time.Now().UTC().Truncate(time.Minute)
		start := now.Add(-15 * time.Minute)
		seed := func(conn driver.Conn, at time.Time, user, scope string, count uint64) {
			require.NoError(t, conn.Exec(ctx, "INSERT INTO "+local+
				" (time, scope, user, client, channel, namespace, op) SELECT ?, ?, ?, 'client-shared', 'chat:room', 'chat', 'publish' FROM numbers(?)",
				at, scope, user, count))
		}
		seed(first, start.Add(5*time.Second), "alice", "default", 2)
		if cluster == "" {
			store = testOpenAnalytics(t, ctx, cfg)
		}
		seed(second, start.Add(55*time.Second), "bob", "default", 5)
		seed(first, start.Add(2*time.Minute), "alice", "default", 30000)
		seed(second, start.Add(2*time.Minute), "bob", "other_scope", 7)
		seed(first, now.Add(-2*time.Hour), "alice", "default", 9)

		var physicalCount uint64
		require.NoError(t, first.QueryRow(ctx, "SELECT count() FROM "+local+" WHERE time = ?", now.Add(-2*time.Hour)).Scan(&physicalCount))
		require.EqualValues(t, 9, physicalCount)

		check := func(from, to time.Time, width uint64, partial bool, wantTotal float64) {
			t.Helper()
			got, err := store.Query(ctx, "trends", analytics.Query{From: from, To: to, Metric: "operations"})
			require.NoError(t, err)
			require.EqualValues(t, width, got.BucketSeconds)
			require.Equal(t, partial, got.Partial)
			require.False(t, got.Truncated)
			if partial {
				require.NotEmpty(t, got.Points)
				require.False(t, got.Points[0].Time.Before(now.Add(-time.Hour).Truncate(time.Duration(width)*time.Second)))
			}

			rows, err := first.Query(ctx, "SELECT toDateTime(intDiv(toUnixTimestamp(time), ?)*?) AS bucket, count() FROM "+read+
				" WHERE scope = 'default' AND time >= ? AND time < ? AND time >= now() - INTERVAL 1 HOUR"+
				" GROUP BY bucket ORDER BY bucket SETTINGS optimize_use_projections = 0, skip_unavailable_shards = 0", width, width, from, to)
			require.NoError(t, err)
			defer func() { require.NoError(t, rows.Close()) }()
			want := map[int64]float64{}
			for rows.Next() {
				var bucket time.Time
				var n uint64
				require.NoError(t, rows.Scan(&bucket, &n))
				want[bucket.Unix()] = float64(n)
			}
			require.NoError(t, rows.Err())

			var total float64
			for _, point := range got.Points {
				require.Equal(t, want[point.Time.Unix()], point.Value, "bucket %s", point.Time)
				delete(want, point.Time.Unix())
				total += point.Value
			}
			require.Empty(t, want, "all populated raw buckets must be represented")
			require.Equal(t, wantTotal, total)
		}

		check(start, now, 60, false, 30007)
		// Write into the older bucket after it has already been queried.
		seed(second, start.Add(30*time.Second), "bob", "default", 4)
		check(start, now, 60, false, 30011)
		check(now.Add(-4*time.Hour), now, 300, true, 30011)

		var projectionParts uint64
		require.NoError(t, first.QueryRow(ctx, "SELECT count() FROM system.projection_parts WHERE database = ? AND table = 'operations' AND name = 'analytics_operation_counts' AND active", db).Scan(&projectionParts))
		require.Positive(t, projectionParts)
		if cluster == "" {
			// A forced projection read verifies the aggregation is eligible on
			// the materialized parts. Store.Query's results above are compared
			// with a separate read that explicitly disables projections.
			var count uint64
			require.NoError(t, first.QueryRow(ctx, "SELECT sum(n) FROM (SELECT scope, time, count() AS n FROM "+local+
				" WHERE scope = 'default' AND time >= ? AND time < ? AND time + INTERVAL 1 HOUR > now() GROUP BY scope, time)"+
				" SETTINGS force_optimize_projection_name = 'analytics_operation_counts'",
				start.Add(2*time.Minute), now).Scan(&count))
			require.EqualValues(t, 30000, count)
		}
	})
}

func TestAnalyticsDashboardRestrictedAccounts(t *testing.T) {
	dsns := testAnalyticsDSNs(t)
	ctx := testAnalyticsContext(t)
	admin := testClickHouse(t, dsns[0])
	now := time.Now().UTC().Truncate(time.Second)
	q := analytics.Query{From: now.Add(-time.Hour), To: now, Metric: "publications_by_source", Channel: "shared"}
	var stores []*analytics.Store
	for i := 1; i <= 2; i++ {
		db := provisionAnalyticsDB(t, ctx, admin, "")
		cfg := testAnalyticsConfig(dsns[:1], db, "")
		cfg.Export.Publications.Enabled = true
		testOpenAnalytics(t, ctx, cfg)
		cfg.ClickHouseDSN = []string{grantAnalyticsWriter(t, ctx, admin, dsns[0], db)}
		cfg.SkipSchemaInitialization = true
		store := testOpenAnalytics(t, ctx, cfg)
		stores = append(stores, store)
		projector, err := analytics.NewProjector(cfg, nil, nil)
		require.NoError(t, err)
		for j := 0; j < i; j++ {
			uid := fmt.Sprintf("publication-%d-%d", i, j)
			row, ok := projector.ProjectPublication(analytics.PublicationEvent{
				UID: uid, Time: now.Add(-time.Minute), Channel: "shared", Source: "client", Size: 17,
			})
			require.True(t, ok)
			require.NoError(t, store.WriteBatch(ctx, []analytics.Row{row}))
		}
	}
	for i, store := range stores {
		got, err := store.Query(ctx, "trends", q)
		require.NoError(t, err)
		var n float64
		for _, point := range got.Points {
			n += point.Value
		}
		require.EqualValues(t, i+1, n)
	}
}

func TestAnalyticsDashboardCatalog(t *testing.T) {
	testAnalyticsTopologies(t, func(t *testing.T, dsns []string, cluster string) {
		ctx := testAnalyticsContext(t)
		first := testClickHouse(t, dsns[0])
		second := first
		if cluster != "" {
			second = testClickHouse(t, dsns[1])
		}
		db := provisionAnalyticsDB(t, ctx, first, cluster)
		cfg := testAnalyticsConfig(dsns, db, cluster)
		enableAllExports(&cfg)
		store := testOpenAnalytics(t, ctx, cfg)
		now := time.Now().UTC().Truncate(time.Minute)
		at := now.Add(-time.Minute + 30*time.Second)
		q := analytics.Query{From: at.Add(-time.Minute), To: now}

		require.NoError(t, first.Exec(ctx, "INSERT INTO "+db+".connections"+
			" (time,connected_at,client,user,name,version,transport,node,latency,labels) VALUES "+
			" (?,?,'web','alice','js','1','websocket','a',1000,map('region','north'))", at, at.Add(-2*time.Minute)))
		require.NoError(t, second.Exec(ctx, "INSERT INTO "+db+".connections"+
			" (time,connected_at,client,user,name,version,transport,node,latency,labels) VALUES "+
			" (?,?,'phone','bob','swift','1','sse','b',2000,map('region','south'))", at, at))
		for _, sample := range []struct {
			conn         driver.Conn
			client, user string
			node         string
			skew         time.Duration
		}{
			{first, "web", "alice", "a", -2 * time.Second},
			{second, "phone", "bob", "b", -time.Second},
		} {
			require.NoError(t, sample.conn.Exec(ctx, "INSERT INTO "+db+".subscriptions"+
				" (time,client,user,channel,namespace,node) VALUES (?,?,?,'chat:room','chat',?)",
				at.Add(sample.skew), sample.client, sample.user, sample.node))
		}
		for _, op := range []struct {
			kind, method     string
			code, disconnect uint32
		}{
			{"rpc", "echo", 100, 0}, {"subscribe", "", 0, 0}, {"connect", "", 0, 0}, {"disconnect", "", 0, 3000},
		} {
			require.NoError(t, first.Exec(ctx, "INSERT INTO "+db+".operations"+
				" (time,client,user,channel,namespace,op,method,error,disconnect,duration) VALUES"+
				" (?,'web','alice','chat:room','chat',?,?,?,?,1000)", at, op.kind, op.method, op.code, op.disconnect))
		}
		require.NoError(t, second.Exec(ctx, "INSERT INTO "+db+".operations"+
			" (time,client,user,channel,namespace,op,duration) VALUES (?,'phone','bob','chat:room','chat','publish',2000)", at))
		require.NoError(t, first.Exec(ctx, "INSERT INTO "+db+".publications"+
			" (time,uid,channel,namespace,source,size,client,user) VALUES"+
			" (?,'both','chat:room','chat','client',17,'web','alice'),"+
			" (?,'missing','chat:unobserved','chat','server',19,'','')", at, at))
		require.NoError(t, first.Exec(ctx, "INSERT INTO "+db+".notifications"+
			" (time,uid,platform,status,error_code) VALUES (?,'push','ios','error','invalid')", at))

		run := func(view string, query analytics.Query) analytics.Result {
			t.Helper()
			result, err := store.Query(ctx, view, query)
			require.NoError(t, err, "%s %s", view, query.Metric)
			return result
		}
		if cluster == "" {
			for _, metric := range []string{
				"operations", "operations_by_type", "operations_by_namespace", "rpc_by_method",
				"errors_by_code", "errors_by_op", "disconnects_by_code", "latency_p50", "latency_p95", "latency_p99",
				"latency_by_op", "latency_by_namespace", "connection_latency", "active_connections", "lifecycle",
				"transport", "sdk", "nodes", "connections_by_label", "active_users", "users_by_label", "connections_per_user",
				"active_subscriptions", "active_channels", "subscriptions_by_namespace", "subscriptions_per_client",
				"subscription_changes", "publications_by_source", "publications_by_namespace", "bytes", "bytes_by_namespace",
				"push_by_platform", "push_funnel", "push_errors",
			} {
				t.Run(metric, func(t *testing.T) {
					query := q
					query.Metric = metric
					if metric == "connections_by_label" || metric == "users_by_label" {
						query.LabelKey = "region"
					}
					result, err := store.Query(ctx, "trends", query)
					require.NoError(t, err)
					require.NotEmpty(t, result.Points)
					var total float64
					for _, point := range result.Points {
						total += point.Value
					}
					require.Positive(t, total)
					require.False(t, result.Partial)
				})
			}
		}

		delivered := q
		delivered.Metric = "delivered"
		result := run("trends", delivered)
		require.True(t, result.Partial, "a publication has no nearby subscription sample")
		require.EqualValues(t, 2, result.Summary["delivered"])
		delivered.Channel = "chat:room"
		result = run("trends", delivered)
		require.False(t, result.Partial)
		require.EqualValues(t, 2, result.Summary["delivered"])

		ranking := q
		ranking.Metric = "top_users_activity"
		result = run("leaderboard", ranking)
		require.Len(t, result.Ranks, 2)
		require.Equal(t, "alice", result.Ranks[0].Name)
		require.EqualValues(t, 4, result.Ranks[0].Total)
		require.Equal(t, "bob", result.Ranks[1].Name)
		require.EqualValues(t, 1, result.Ranks[1].Total)

		connection := q
		connection.Client = "phone"
		result = run("connection", connection)
		require.Len(t, result.Profiles, 1)
		require.Equal(t, "bob", result.Profiles[0].User)
		require.Equal(t, "b", result.Profiles[0].Node)
		require.EqualValues(t, 2000, result.Profiles[0].LatencyP95)
		require.Empty(t, result.Events)
		require.EqualValues(t, 1, result.Summary["operations"])
	})
}
