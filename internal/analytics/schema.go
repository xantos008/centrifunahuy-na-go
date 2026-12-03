// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Column order is the native batch order. Only additive migration columns
// can be synthesized on an existing table; a missing base column needs review.
type column struct {
	name     string
	typ      string
	additive bool
}

type tableSchema struct {
	name     string
	shardKey string
	columns  []column
}

var schemas = map[string]tableSchema{
	"connections": {"connections", "client", []column{
		{"client", "String", false}, {"user", "String", false}, {"name", "String", false}, {"version", "String", false},
		{"transport", "String", false}, {"headers", "Map(String, Array(String))", false}, {"metadata", "Map(String, Array(String))", false},
		{"labels", "Map(String, String)", true}, {"latency", "Int64", true}, {"node", "String", true}, {"protocol", "String", true}, {"connected_at", "DateTime", true}, {"time", "DateTime", false},
	}},
	"subscriptions": {"subscriptions", "client", []column{
		{"client", "String", false}, {"user", "String", false}, {"channel", "String", true}, {"namespace", "String", true}, {"node", "String", true}, {"time", "DateTime", false},
	}},
	"operations": {"operations", "client", []column{
		{"client", "String", false}, {"user", "String", false}, {"op", "String", false}, {"channel", "String", false}, {"method", "String", false},
		{"error", "UInt32", false}, {"disconnect", "UInt32", false}, {"duration", "UInt64", false}, {"labels", "Map(String, String)", true}, {"namespace", "String", true}, {"node", "String", true}, {"time", "DateTime", false},
	}},
	"publications": {"publications", "channel", []column{
		{"uid", "String", false}, {"channel", "String", false}, {"source", "String", false}, {"size", "UInt64", false}, {"client", "String", false}, {"user", "String", false},
		{"namespace", "String", true}, {"node", "String", true}, {"time", "DateTime", false},
	}},
	"notifications": {"notifications", "uid", []column{
		{"uid", "String", false}, {"provider", "String", false}, {"type", "String", false}, {"recipient", "String", false}, {"device_id", "String", false},
		{"platform", "String", false}, {"user", "String", false}, {"msg_id", "String", false}, {"status", "String", false}, {"error_message", "String", false}, {"error_code", "String", false}, {"time", "DateTime", false},
	}},
}

func (c column) definition() string {
	def := c.name + " " + c.typ
	if c.name == "scope" {
		def += " DEFAULT 'default'"
	}
	return def
}

func (s tableSchema) allColumns() []column {
	cols := make([]column, 0, len(s.columns)+1)
	cols = append(cols, s.columns...)
	return append(cols, column{"scope", "String", true})
}

type deployment struct {
	database string
	cluster  string
}

// A preprovisioned deployment can report every outstanding statement in one
// startup attempt. Connectivity failures still stop the probe immediately.
type schemaAction string

func (a schemaAction) Error() string { return "required ClickHouse analytics DDL: " + string(a) }

func (d deployment) qualified(name string) string { return "`" + d.database + "`." + name }

func (d deployment) onCluster() string {
	if d.cluster != "" {
		return " ON CLUSTER `" + d.cluster + "`"
	}
	return ""
}

func (d deployment) tableDDL(s tableSchema, distributed bool, ttl string) string {
	name := d.qualified(s.name)
	if distributed {
		return fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s_distributed%s AS %s ENGINE = Distributed('%s', '%s', '%s', murmurHash3_64(%s))",
			name, d.onCluster(), name, d.cluster, d.database, s.name, s.shardKey)
	}
	engine := "MergeTree"
	if d.cluster != "" {
		engine = "ReplicatedMergeTree('/clickhouse/tables/{shard}/{database}/{table}', '{replica}')"
	}
	var defs []string
	for _, c := range s.allColumns() {
		defs = append(defs, c.definition())
	}
	return fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s%s (%s) ENGINE = %s PARTITION BY toYYYYMMDD(time) ORDER BY (scope, time) TTL time + INTERVAL %s",
		name, d.onCluster(), strings.Join(defs, ", "), engine, ttl)
}

func schemaColumns(ctx context.Context, conn driver.Conn, database, table string) (map[string]string, error) {
	rows, err := conn.Query(ctx, "SELECT name, type FROM system.columns WHERE database = ? AND table = ?", database, table)
	if err != nil {
		return nil, errors.New("could not inspect ClickHouse analytics columns")
	}
	defer func() { _ = rows.Close() }()
	cols := make(map[string]string)
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			return nil, errors.New("could not read ClickHouse analytics column type")
		}
		cols[name] = typ
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("incomplete ClickHouse analytics schema probe")
	}
	return cols, nil
}

// The probe also runs in operator-managed mode. Diagnostics contain only
// validated identifiers, fixed types and canonical retention intervals.
func (d deployment) ensureTable(ctx context.Context, conn driver.Conn, s tableSchema, table string, manage bool, ttl string) error {
	create := d.tableDDL(s, table != s.name, ttl)
	columns, err := schemaColumns(ctx, conn, d.database, table)
	if err != nil {
		return err
	}
	if len(columns) == 0 || (manage && d.cluster != "") {
		if !manage || conn.Exec(ctx, create) != nil {
			return schemaAction(create)
		}
		columns, err = schemaColumns(ctx, conn, d.database, table)
		if err != nil {
			return err
		}
	}
	var missing []string
	for _, c := range s.allColumns() {
		typ, exists := columns[c.name]
		if (!exists && !c.additive) || (exists && typ != c.typ) {
			return fmt.Errorf("incompatible ClickHouse analytics schema: %s.%s requires %s", d.qualified(table), c.name, c.typ)
		}
		// In cluster mode reissue idempotent migrations on every shard: an
		// interrupted previous ON CLUSTER can have completed on this shard.
		if !exists || manage && d.cluster != "" && c.additive {
			missing = append(missing, "ADD COLUMN IF NOT EXISTS "+c.definition())
		}
	}
	if len(missing) > 0 {
		alter := "ALTER TABLE " + d.qualified(table) + d.onCluster() + " " + strings.Join(missing, ", ")
		if !manage || conn.Exec(ctx, alter) != nil {
			return schemaAction(alter)
		}
	}
	return nil
}

// Schema versions apply to the entire deployment. Cluster nodes share one
// replicated ledger across shards; event tables have a replication group per shard.
func (d deployment) initLedger(ctx context.Context, conn driver.Conn) error {
	engine := "ReplacingMergeTree"
	if d.cluster != "" {
		engine = "ReplicatedReplacingMergeTree('/cedrazeka/schema/" + d.cluster + "/{database}/{table}', '{shard}-{replica}')"
	}
	ddl := "CREATE TABLE IF NOT EXISTS " + d.qualified("analytics_schema_versions") + d.onCluster() +
		" (kind String, version UInt16) ENGINE = " + engine + " ORDER BY (kind, version)"
	if err := conn.Exec(ctx, ddl); err != nil {
		return fmt.Errorf("provision the ClickHouse analytics schema version table with: %s", ddl)
	}
	return nil
}
