// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package adminsnapshot

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"
)

func openSnapshotPostgres(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("PostgreSQL snapshot storage requires a DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL snapshot storage DSN")
	}
	cfg.MaxConns = min(cfg.MaxConns, storageMaxConnections)
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	if cfg.ConnConfig.ConnectTimeout <= 0 || cfg.ConnConfig.ConnectTimeout > storageTimeout {
		cfg.ConnConfig.ConnectTimeout = storageTimeout
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, snapshotStorageError("initialize PostgreSQL snapshot storage", err)
	}
	return pool, nil
}

func (s *Storage) Save(ctx context.Context, meta Meta) error {
	ctx, cancel := context.WithTimeout(ctx, storageTimeout)
	defer cancel()
	_, err := s.pool.Exec(ctx, `
INSERT INTO cedrazeka_snapshot.snapshots
    (scope, snapshot_id, kind, created_at, expires_at, nodes_known, nodes_responded, partial)
VALUES ('default', $1, $2, $3, $4, $5, $6, $7)
`, meta.ID, meta.Kind, meta.CreatedAt, meta.ExpiresAt, meta.NodesKnown, meta.NodesResponded, meta.Partial)
	if err != nil {
		return snapshotStorageError("save PostgreSQL snapshot metadata", err)
	}
	return nil
}

const snapshotMetadataSelect = `
SELECT snapshot_id, kind, created_at, expires_at, nodes_known, nodes_responded, partial
FROM cedrazeka_snapshot.snapshots
WHERE scope = 'default' AND expires_at > now()`

func (s *Storage) Get(ctx context.Context, id string) (Meta, error) {
	ctx, cancel := context.WithTimeout(ctx, storageTimeout)
	defer cancel()
	row := s.pool.QueryRow(ctx, snapshotMetadataSelect+" AND snapshot_id = $1", id)
	meta, err := scanSnapshotMeta(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Meta{}, ErrNotFound
	}
	if err != nil {
		return Meta{}, snapshotStorageError("read PostgreSQL snapshot metadata", err)
	}
	return meta, nil
}

func (s *Storage) List(ctx context.Context, before time.Time, beforeID string, limit int) ([]Meta, error) {
	ctx, cancel := context.WithTimeout(ctx, storageTimeout)
	defer cancel()
	limit = min(max(1, limit), storageMaxPage)
	order := " ORDER BY created_at DESC, snapshot_id DESC LIMIT $1"
	var rows pgx.Rows
	var err error
	if before.IsZero() {
		rows, err = s.pool.Query(ctx, snapshotMetadataSelect+order, limit)
	} else {
		rows, err = s.pool.Query(ctx, snapshotMetadataSelect+" AND (created_at, snapshot_id) < ($2, $3)"+order, limit, before, beforeID)
	}
	if err != nil {
		return nil, snapshotStorageError("list PostgreSQL snapshot metadata", err)
	}
	result, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Meta, error) {
		return scanSnapshotMeta(row)
	})
	if err != nil {
		return nil, snapshotStorageError("list PostgreSQL snapshot metadata", err)
	}
	return result, nil
}

func scanSnapshotMeta(row pgx.Row) (Meta, error) {
	var meta Meta
	if err := row.Scan(&meta.ID, &meta.Kind, &meta.CreatedAt, &meta.ExpiresAt,
		&meta.NodesKnown, &meta.NodesResponded, &meta.Partial); err != nil {
		return Meta{}, err
	}
	meta.CreatedAt = meta.CreatedAt.UTC()
	meta.ExpiresAt = meta.ExpiresAt.UTC()
	return meta, nil
}

func (s *Storage) runCleanup(ctx context.Context) {
	defer close(s.done)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.cleanupExpired(ctx); err != nil && ctx.Err() == nil {
			log.Warn().Err(err).Send()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Storage) cleanupExpired(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, storageTimeout)
	defer cancel()
	// Each cleanup transaction deletes at most one page of expired metadata.
	_, err := s.pool.Exec(ctx, `
WITH expired AS (
    SELECT snapshot_id
    FROM cedrazeka_snapshot.snapshots
    WHERE scope = 'default' AND expires_at <= now()
    ORDER BY expires_at, snapshot_id
    LIMIT 1000
)
DELETE FROM cedrazeka_snapshot.snapshots AS snapshots
USING expired
WHERE snapshots.scope = 'default' AND snapshots.snapshot_id = expired.snapshot_id
`)
	if err != nil {
		return snapshotStorageError("expire PostgreSQL snapshot metadata", err)
	}
	return nil
}
