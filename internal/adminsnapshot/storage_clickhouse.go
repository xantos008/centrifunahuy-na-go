// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package adminsnapshot

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/xantos008/centrifunahuy-na-go/internal/chstore"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const clickHouseInitTimeout = 30 * time.Second
const snapshotConnectionsTable = "snapshot_connections"

type snapshotTables struct {
	connections string
	channels    string
}

func openSnapshotClickHouse(ctx context.Context, cfg configtypes.ClickHouseAnalytics) (driver.Conn, snapshotTables, error) {
	database, err := cfg.DatabaseName()
	if err != nil {
		return nil, snapshotTables{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, clickHouseInitTimeout)
	defer cancel()
	ch, err := chstore.Open(ctx, cfg)
	if err != nil {
		return nil, snapshotTables{}, err
	}
	tables, err := initializeSnapshotClickHouse(ctx, ch, database, cfg.ClickHouseCluster, !cfg.SkipSchemaInitialization)
	if err != nil {
		_ = ch.Close()
		return nil, snapshotTables{}, err
	}
	return ch, tables, nil
}

func initializeSnapshotClickHouse(ctx context.Context, ch driver.Conn, database, cluster string, manageSchema bool) (snapshotTables, error) {
	connections, connectionDDL := snapshotClickHouseSchema(database, cluster,
		snapshotConnectionsTable, "client", `
    user String,
    labels Map(String, String) DEFAULT map(),
    channels Array(String),
    transport LowCardinality(String),
    app_name String,
    app_version String`)
	channels, channelDDL := snapshotClickHouseSchema(database, cluster,
		"snapshot_channels", "channel", "    num_clients UInt64")
	if manageSchema {
		for _, query := range append(connectionDDL, channelDDL...) {
			if err := ch.Exec(ctx, query); err != nil {
				return snapshotTables{}, snapshotStorageError("initialize ClickHouse snapshot schema", err)
			}
		}
	}
	connectionTables := []string{snapshotConnectionsTable}
	if cluster != "" {
		connectionTables = append(connectionTables, snapshotConnectionsTable+"_distributed")
	}
	for _, table := range connectionTables {
		if err := ensureSnapshotLabels(ctx, ch, database, cluster, table, manageSchema); err != nil {
			return snapshotTables{}, err
		}
	}
	return snapshotTables{connections: connections, channels: channels}, nil
}

func ensureSnapshotLabels(ctx context.Context, ch driver.Conn, database, cluster, table string, manageSchema bool) error {
	const labelsType = "Map(String, String)"
	if manageSchema {
		ddl := fmt.Sprintf("ALTER TABLE `%s`.%s%s ADD COLUMN IF NOT EXISTS labels %s DEFAULT map()",
			database, table, snapshotOnCluster(cluster), labelsType)
		if err := ch.Exec(ctx, ddl); err != nil {
			return snapshotStorageError("add ClickHouse snapshot labels column", err)
		}
	}
	var columnType string
	if err := ch.QueryRow(ctx, "SELECT any(type) FROM system.columns WHERE database = ? AND table = ? AND name = 'labels'",
		database, table).Scan(&columnType); err != nil {
		return snapshotStorageError("check ClickHouse snapshot labels column", err)
	}
	if columnType != labelsType {
		return fmt.Errorf("incompatible ClickHouse snapshot schema: %s.labels requires %s", table, labelsType)
	}
	return nil
}

// Database and cluster names are validated; name, key and payload are fixed
// schema definitions. Scope and expiry are fields of the Cedrazeka schema.
func snapshotClickHouseSchema(database, cluster, name, key, payload string) (string, []string) {
	table := fmt.Sprintf("`%s`.%s", database, name)
	engine := "ReplacingMergeTree()"
	onCluster := snapshotOnCluster(cluster)
	if cluster != "" {
		engine = "ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/{database}/{table}', '{replica}')"
	}
	local := fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s%s (
    scope LowCardinality(String),
    snapshot_id String,
    created_at DateTime64(6, 'UTC'),
    expires_at DateTime64(6, 'UTC'),
    node String,
    %s String,
%s
)
ENGINE = %s
PARTITION BY toYYYYMMDD(created_at)
ORDER BY (scope, snapshot_id, node, %s)
TTL toDateTime(expires_at) + INTERVAL 1 SECOND
`, table, onCluster, key, payload, engine, key)
	if cluster == "" {
		return table, []string{local}
	}
	distributedTable := table + "_distributed"
	distributed := fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s%s AS %s
ENGINE = Distributed('%s', '%s', '%s', cityHash64(snapshot_id, node))
`, distributedTable, onCluster, table, cluster, database, name)
	return distributedTable, []string{local, distributed}
}

func snapshotOnCluster(cluster string) string {
	if cluster == "" {
		return ""
	}
	return " ON CLUSTER `" + cluster + "`"
}

func (s *Storage) WriteRows(ctx context.Context, meta Meta, node string, rows []Row) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, storageTimeout)
	defer cancel()
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
		"async_insert":                  0,
		"distributed_foreground_insert": 1,
		"skip_unavailable_shards":       0,
	}))
	var target string
	switch meta.Kind {
	case Connections:
		target = s.tables.connections + " (scope, snapshot_id, created_at, expires_at, node, client, user, labels, channels, transport, app_name, app_version)"
	case Channels:
		target = s.tables.channels + " (scope, snapshot_id, created_at, expires_at, node, channel, num_clients)"
	default:
		return errors.New("invalid ClickHouse snapshot kind")
	}
	batch, err := s.ch.PrepareBatch(ctx, "INSERT INTO "+target)
	if err != nil {
		return snapshotStorageError("prepare ClickHouse snapshot rows", err)
	}
	defer func() {
		if !batch.IsSent() {
			_ = batch.Abort()
		}
	}()
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		if meta.Kind == Connections {
			err = batch.Append("default", meta.ID, meta.CreatedAt, meta.ExpiresAt, node,
				row.Key, row.User, row.Labels, row.Channels, row.Transport, row.AppName, row.AppVersion)
		} else {
			err = batch.Append("default", meta.ID, meta.CreatedAt, meta.ExpiresAt, node, row.Key, uint64(row.NumClients))
		}
		if err != nil {
			return snapshotStorageError("append ClickHouse snapshot row", err)
		}
	}
	if err := batch.Send(); err != nil {
		return snapshotStorageError("write ClickHouse snapshot rows", err)
	}
	return nil
}

func (s *Storage) Rows(ctx context.Context, meta Meta, page Page) ([]Row, error) {
	ctx, cancel := context.WithTimeout(ctx, storageTimeout)
	defer cancel()
	if !meta.ExpiresAt.After(time.Now()) {
		return nil, ErrNotFound
	}
	if len(meta.NodesResponded) == 0 {
		return []Row{}, nil
	}
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
		"skip_unavailable_shards": 0,
		"max_execution_time":      int(storageTimeout.Seconds()),
		"max_memory_usage":        128 << 20,
	}))
	// The driver binds row and filter values. Only the validated table identifier
	// and fixed clauses become part of the SQL text.
	var selectFrom, key string
	switch meta.Kind {
	case Connections:
		selectFrom = "SELECT node, client, user, labels, channels, transport, app_name, app_version FROM " + s.tables.connections
		key = "client"
	case Channels:
		selectFrom = "SELECT node, channel, num_clients FROM " + s.tables.channels
		key = "channel"
	default:
		return nil, errors.New("invalid ClickHouse snapshot kind")
	}
	query := selectFrom + ` FINAL
WHERE scope = 'default' AND snapshot_id = ? AND expires_at > now64(6)
  AND has(?, node) AND (node, ` + key + `) > (?, ?)`
	values := []any{meta.ID, meta.NodesResponded, page.AfterNode, page.AfterKey}
	if meta.Kind == Connections && page.User != "" {
		query += " AND user = ?"
		values = append(values, page.User)
	}
	if page.Channel != "" {
		if meta.Kind == Channels {
			query += " AND channel = ?"
		} else {
			query += " AND has(channels, ?)"
		}
		values = append(values, page.Channel)
	}
	limit := min(max(1, page.Limit), storageMaxPage)
	rows, err := s.ch.Query(ctx, query+" ORDER BY node, "+key+" LIMIT ?", append(values, limit)...)
	if err != nil {
		return nil, snapshotStorageError("query ClickHouse snapshot rows", err)
	}
	defer func() { _ = rows.Close() }()
	result := make([]Row, 0, limit)
	for rows.Next() {
		var row Row
		var err error
		if meta.Kind == Connections {
			err = rows.Scan(&row.Node, &row.Key, &row.User, &row.Labels, &row.Channels, &row.Transport,
				&row.AppName, &row.AppVersion)
		} else {
			var count uint64
			err = rows.Scan(&row.Node, &row.Key, &count)
			row.NumClients = int(count)
		}
		if err != nil {
			return nil, snapshotStorageError("read ClickHouse snapshot row", err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, snapshotStorageError("read ClickHouse snapshot rows", err)
	}
	return result, nil
}
