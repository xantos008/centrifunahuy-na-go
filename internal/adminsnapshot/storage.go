// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package adminsnapshot

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const (
	storageTimeout        = 5 * time.Second
	storageMaxConnections = 4
	storageMaxPage        = 501 // Includes the extra row used to detect another page.
)

// Storage keeps metadata in PostgreSQL and the rows in native ClickHouse.
type Storage struct {
	pool     *pgxpool.Pool
	ownsPool bool
	ch       driver.Conn
	tables   snapshotTables
	stop     context.CancelFunc
	done     chan struct{}
	close    sync.Once
}

func NewStorage(ctx context.Context, pgDSN string, cfg configtypes.ClickHouseAnalytics) (*Storage, error) {
	return newStorage(ctx, pgDSN, nil, cfg)
}

// NewStorageWithPool uses a primary pool managed by the caller.
func NewStorageWithPool(ctx context.Context, pool *pgxpool.Pool, cfg configtypes.ClickHouseAnalytics) (*Storage, error) {
	return newStorage(ctx, "", pool, cfg)
}

func newStorage(ctx context.Context, pgDSN string, pool *pgxpool.Pool, cfg configtypes.ClickHouseAnalytics) (*Storage, error) {
	if !cfg.Snapshots.Enabled {
		return nil, errors.New("snapshot storage is disabled")
	}
	if err := cfg.ValidateSnapshots(); err != nil {
		return nil, err
	}
	ownsPool := pool == nil
	if ownsPool {
		var err error
		pool, err = openSnapshotPostgres(ctx, pgDSN)
		if err != nil {
			return nil, err
		}
	}
	ch, tables, err := openSnapshotClickHouse(ctx, cfg)
	if err != nil {
		if ownsPool {
			pool.Close()
		}
		return nil, err
	}
	cleanupCtx, stop := context.WithCancel(context.Background())
	s := &Storage{pool: pool, ownsPool: ownsPool, ch: ch, tables: tables, stop: stop, done: make(chan struct{})}
	go s.runCleanup(cleanupCtx)
	return s, nil
}

func (s *Storage) Close() {
	s.close.Do(func() {
		s.stop()
		<-s.done
		if err := s.ch.Close(); err != nil {
			log.Warn().Err(snapshotStorageError("close ClickHouse snapshot storage", err)).Send()
		}
		if s.ownsPool {
			s.pool.Close()
		}
	})
}

// Driver errors may contain DSNs, query values, or TLS file paths.
func snapshotStorageError(action string, err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s: %w", action, context.DeadlineExceeded)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %w", action, context.Canceled)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%s (SQLSTATE %s)", action, pgErr.Code)
	}
	var chErr *clickhouse.Exception
	if errors.As(err, &chErr) {
		return fmt.Errorf("%s (ClickHouse code %d)", action, chErr.Code)
	}
	return errors.New(action)
}
