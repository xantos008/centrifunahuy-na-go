// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package pgoutbox

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/xantos008/centrifunahuy-na-go/internal/pgschema"
)

func cursorTable(shardLock string) (string, error) {
	// Use PostgreSQL's unquoted identifier folding, like the broker schema.
	table := strings.TrimSuffix(shardLock, "_shard_lock") + "_fanout"
	return table, pgschema.ValidateTablePrefix("PostgreSQL fan-out", table)
}

// EnsureFanoutSchema installs the optional checkpoint table during the
// broker's primary-side schema initialization. Serialize concurrent starters.
func EnsureFanoutSchema(ctx context.Context, primary *pgxpool.Pool, shardLock string) error {
	table, err := cursorTable(shardLock)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, primary, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7402, hashtext(lower($1)))", table); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+table+" (lock_id bigint PRIMARY KEY, last_id bigint NOT NULL)")
		return err
	})
}

// Fanout holds a bounded pool of primary sessions for advisory locks.
// Reserving these sessions separately leaves the application's data pool
// available for writes even when a single node leads every shard.
type Fanout struct {
	Locks *pgxpool.Pool
	table string
}

func StartFanout(ctx context.Context, primary *pgxpool.Pool, shardLock string, base int64, shards int, initialCursor int64) (*Fanout, error) {
	if shards <= 0 || shards > math.MaxInt16+1 || base > math.MaxInt64-int64(shards-1) {
		return nil, fmt.Errorf("invalid fan-out advisory lock range")
	}
	table, err := cursorTable(shardLock)
	if err != nil {
		return nil, err
	}
	// Only the first node seeds this range. Later nodes resume the last
	// acknowledged batch, including rows committed during a leadership gap.
	_, err = primary.Exec(ctx, "INSERT INTO "+table+" (lock_id,last_id) SELECT id,$3 FROM generate_series($1::bigint,$2::bigint) AS id ON CONFLICT DO NOTHING", base, base+int64(shards-1), initialCursor)
	if err != nil {
		return nil, fmt.Errorf("initialize PostgreSQL fan-out checkpoints: %w", err)
	}
	cfg := primary.Config()
	cfg.MinConns, cfg.MinIdleConns, cfg.MaxConns = 0, 0, int32(shards)
	locks, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Fanout{Locks: locks, table: table}, nil
}

func (f *Fanout) load(ctx context.Context, conn *pgxpool.Conn, lockID int64) (int64, error) {
	var cursor int64
	err := conn.QueryRow(ctx, "SELECT last_id FROM "+f.table+" WHERE lock_id=$1", lockID).Scan(&cursor)
	return cursor, err
}

func (f *Fanout) store(ctx context.Context, conn *pgxpool.Conn, lockID, cursor int64) error {
	result, err := conn.Exec(ctx, "UPDATE "+f.table+" SET last_id=$2 WHERE lock_id=$1", lockID, cursor)
	if err == nil && result.RowsAffected() != 1 {
		return fmt.Errorf("missing checkpoint for PostgreSQL fan-out lock %d", lockID)
	}
	return err
}
