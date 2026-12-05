// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package database owns the PostgreSQL pools for shared feature storage.
package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type namedPool struct {
	name string
	pool *pgxpool.Pool
}

// Pools owns one primary and one pool for each configured replica.
type Pools struct {
	all []namedPool
}

// Open builds the pools without connecting. The application owns their
// lifetime, and each consumer decides whether it requires a startup query.
func Open(ctx context.Context, cfg configtypes.DatabasePostgreSQL) (*Pools, error) {
	primary, err := openPool(ctx, cfg.DSN, cfg.MaxConnections())
	if err != nil {
		return nil, fmt.Errorf("database.postgresql.dsn: %w", err)
	}
	pools := &Pools{all: make([]namedPool, 0, len(cfg.ReplicaDSN)+1)}
	pools.all = append(pools.all, namedPool{"primary", primary})
	for i, dsn := range cfg.ReplicaDSN {
		pool, err := openPool(ctx, dsn, cfg.MaxConnections())
		if err != nil {
			pools.Close()
			return nil, fmt.Errorf("database.postgresql.replica_dsn[%d]: %w", i, err)
		}
		pools.all = append(pools.all, namedPool{fmt.Sprintf("replica_%d", i), pool})
	}
	return pools, nil
}

func openPool(ctx context.Context, dsn string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection configuration")
	}
	const connectTimeout = 5 * time.Second
	if cfg.ConnConfig.ConnectTimeout <= 0 || cfg.ConnConfig.ConnectTimeout > connectTimeout {
		cfg.ConnConfig.ConnectTimeout = connectTimeout
	}
	cfg.MaxConns = maxConns
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("could not initialize PostgreSQL connection pool")
	}
	return pool, nil
}

func (p *Pools) Primary() *pgxpool.Pool {
	return p.all[0].pool
}

func (p *Pools) Close() {
	for _, entry := range p.all {
		entry.pool.Close()
	}
}
