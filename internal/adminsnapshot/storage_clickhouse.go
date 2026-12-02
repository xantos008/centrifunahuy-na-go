// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package adminsnapshot

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const clickHouseInitTimeout = 30 * time.Second

type snapshotTables struct {
	connections string
	channels    string
}

func openSnapshotClickHouse(ctx context.Context, cfg configtypes.ClickHouseAnalytics) (driver.Conn, snapshotTables, error) {
	options, err := snapshotClickHouseOptions(cfg)
	if err != nil {
		return nil, snapshotTables{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, clickHouseInitTimeout)
	defer cancel()
	if !cfg.SkipPingOnStart {
		for _, address := range options.Addr {
			only := options
			only.Addr = []string{address}
			if err := pingSnapshotClickHouse(ctx, only); err != nil {
				return nil, snapshotTables{}, err
			}
		}
	}
	ch, err := clickhouse.Open(&options)
	if err != nil {
		return nil, snapshotTables{}, snapshotStorageError("open ClickHouse snapshot storage", err)
	}
	connections, connectionDDL := snapshotClickHouseSchema(cfg.ClickHouseDatabase, cfg.ClickHouseCluster,
		"snapshot_connections", "client", `
    user String,
    labels Map(String, String),
    channels Array(String),
    transport LowCardinality(String),
    app_name String,
    app_version String`)
	channels, channelDDL := snapshotClickHouseSchema(cfg.ClickHouseDatabase, cfg.ClickHouseCluster,
		"snapshot_channels", "channel", "    num_clients UInt64")
	if !cfg.SkipSchemaInitialization {
		for _, query := range append(connectionDDL, channelDDL...) {
			if err := ch.Exec(ctx, query); err != nil {
				_ = ch.Close()
				return nil, snapshotTables{}, snapshotStorageError("initialize ClickHouse snapshot schema", err)
			}
		}
	}
	return ch, snapshotTables{connections: connections, channels: channels}, nil
}

func snapshotClickHouseOptions(cfg configtypes.ClickHouseAnalytics) (clickhouse.Options, error) {
	tlsConfig, err := cfg.TLS.ToGoTLSConfig("ClickHouse snapshot storage")
	if err != nil {
		return clickhouse.Options{}, snapshotStorageError("initialize ClickHouse snapshot TLS", err)
	}
	options := clickhouse.Options{
		Protocol:             clickhouse.Native,
		TLS:                  tlsConfig,
		Auth:                 clickhouse.Auth{Database: cfg.ClickHouseDatabase},
		Addr:                 make([]string, 0, len(cfg.ClickHouseDSN)),
		DialTimeout:          storageTimeout,
		ReadTimeout:          storageTimeout,
		MaxOpenConns:         storageMaxConnections,
		MaxIdleConns:         2,
		ConnOpenStrategy:     clickhouse.ConnOpenInOrder,
		FreeBufOnConnRelease: true,
	}
	for _, dsn := range cfg.ClickHouseDSN {
		u, err := url.Parse(dsn)
		if err != nil {
			return clickhouse.Options{}, errors.New("invalid native ClickHouse snapshot address")
		}
		options.Addr = append(options.Addr, u.Host)
		options.Auth.Username = u.User.Username()
		options.Auth.Password, _ = u.User.Password()
	}
	return options, nil
}

func pingSnapshotClickHouse(ctx context.Context, options clickhouse.Options) error {
	ch, err := clickhouse.Open(&options)
	if err != nil {
		return snapshotStorageError("open ClickHouse snapshot storage", err)
	}
	defer func() { _ = ch.Close() }()
	ctx, cancel := context.WithTimeout(ctx, storageTimeout)
	defer cancel()
	if err := ch.Ping(ctx); err != nil {
		return snapshotStorageError("ping ClickHouse snapshot storage", err)
	}
	return nil
}

// Database and cluster names are validated; name, key and payload are fixed
// schema definitions. Scope and expiry are fields of the Cedrazeka schema.
func snapshotClickHouseSchema(database, cluster, name, key, payload string) (string, []string) {
	table := fmt.Sprintf("`%s`.%s", database, name)
	engine := "ReplacingMergeTree()"
	onCluster := ""
	if cluster != "" {
		engine = "ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/{database}/{table}', '{replica}')"
		onCluster = " ON CLUSTER `" + cluster + "`"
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
