// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package analytics stores projected realtime events in a deployment's ClickHouse database.
package analytics

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/xantos008/centrifunahuy-na-go/internal/chstore"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type Store struct {
	conn       driver.Conn
	inserts    map[string]string
	deployment deployment
	config     configtypes.ClickHouseAnalytics
	reads      chan struct{}
	privacy    *Projector
}

// Open verifies the schema of each enabled export before accepting writes.
func Open(ctx context.Context, cfg configtypes.ClickHouseAnalytics) (*Store, error) {
	if !cfg.Enabled {
		return nil, errors.New("enable ClickHouse analytics before opening storage")
	}
	if err := cfg.ValidateExports(); err != nil {
		return nil, err
	}
	db, err := cfg.DatabaseName()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	conn, err := chstore.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	privacy, err := NewProjector(cfg, nil, nil)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	s := &Store{conn: conn, inserts: make(map[string]string), deployment: deployment{db, cfg.ClickHouseCluster}, config: cfg, reads: make(chan struct{}, 2), privacy: privacy}
	if err := s.prepare(ctx, cfg, deployment{db, cfg.ClickHouseCluster}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) prepare(ctx context.Context, cfg configtypes.ClickHouseAnalytics, d deployment) error {
	kinds := cfg.Export.EnabledKinds()
	manage := !cfg.SkipSchemaInitialization
	if manage && len(kinds) > 0 {
		if err := d.initLedger(ctx, s.conn); err != nil {
			return err
		}
	}
	ledger := d.qualified("analytics_schema_versions")
	var changes []error
	for _, kind := range kinds {
		schema := schemas[kind]
		opts, _ := cfg.Export.Options(kind)
		ttl, err := opts.SQLInterval()
		if err != nil {
			return err
		}
		var version uint16
		if manage {
			if err := s.conn.QueryRow(ctx, "SELECT max(version) FROM "+ledger+" WHERE kind = ?", kind).Scan(&version); err != nil {
				return errors.New("could not read ClickHouse analytics schema version")
			}
			if version > 1 {
				return errors.New("stored ClickHouse analytics schema requires a newer server")
			}
		}
		tables := []string{kind}
		if d.cluster != "" {
			tables = append(tables, kind+"_distributed")
		}
		for _, table := range tables {
			err := d.ensureTable(ctx, s.conn, schema, table, manage, ttl)
			if err == nil {
				continue
			}
			var action schemaAction
			if manage || !errors.As(err, &action) {
				return err
			}
			changes = append(changes, action)
		}
		if manage && kind == configtypes.AnalyticsOperations {
			ddl := "ALTER TABLE " + d.qualified(kind) + d.onCluster() + " ADD PROJECTION IF NOT EXISTS analytics_operation_counts (SELECT scope, time, count() GROUP BY scope, time)"
			if err := s.conn.Exec(ctx, ddl); err != nil {
				return schemaAction(ddl)
			}
		}
		if manage && version == 0 {
			if err := s.conn.Exec(ctx, "INSERT INTO "+ledger+" (kind,version) VALUES (?,1)", kind); err != nil {
				return errors.New("could not record ClickHouse analytics schema version")
			}
		}
		var names []string
		for _, c := range schema.allColumns() {
			names = append(names, c.name)
		}
		target := d.qualified(tables[len(tables)-1])
		s.inserts[kind] = "INSERT INTO " + target + " (" + strings.Join(names, ",") + ")"
	}
	return errors.Join(changes...)
}

func (s *Store) Close() error { return s.conn.Close() }

// WriteBatch sends one kind of projected rows. ClickHouse receives explicit
// column names so upgraded tables can retain old columns in their original positions.
func (s *Store) WriteBatch(ctx context.Context, rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	if !isProjectedRow(rows[0]) {
		return errors.New("invalid analytics row")
	}
	kind := rows[0].Kind()
	query, ok := s.inserts[kind]
	if !ok {
		return errors.New("analytics export is disabled")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"async_insert": 0, "distributed_foreground_insert": 1, "skip_unavailable_shards": 0}))
	batch, err := s.conn.PrepareBatch(ctx, query)
	if err != nil {
		return errors.New("could not prepare ClickHouse analytics batch")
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
		if !isProjectedRow(row) || row.Kind() != kind {
			return errors.New("invalid or mixed analytics batch")
		}
		if err := row.AppendTo(batch); err != nil {
			return errors.New("could not append projected analytics row")
		}
	}
	if err := batch.Send(); err != nil {
		return errors.New("could not write ClickHouse analytics batch")
	}
	return nil
}
