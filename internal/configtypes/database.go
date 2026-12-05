// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultDatabasePoolSize = 16

// Database configures the shared database for persistent features.
type Database struct {
	Enabled    bool               `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables the shared feature database."`
	PostgreSQL DatabasePostgreSQL `mapstructure:"postgresql" json:"postgresql" envconfig:"postgresql" yaml:"postgresql" toml:"postgresql" doc:"PostgreSQL connection configuration for the shared feature database."`
}

type DatabasePostgreSQL struct {
	DSN         string   `mapstructure:"dsn" json:"dsn" envconfig:"dsn" yaml:"dsn" toml:"dsn" expose:"url" doc:"PostgreSQL connection string for the shared feature database."`
	ReplicaDSN  []string `mapstructure:"replica_dsn" json:"replica_dsn" envconfig:"replica_dsn" yaml:"replica_dsn" toml:"replica_dsn" expose:"url" doc:"PostgreSQL replica connection strings for features that support replica reads."`
	PoolMaxSize int32    `mapstructure:"pool_max_size" json:"pool_max_size" envconfig:"pool_max_size" yaml:"pool_max_size" toml:"pool_max_size" default:"16" expose:"full" doc:"Maximum connections per shared PostgreSQL pool. Zero uses the default."`
}

func (c DatabasePostgreSQL) MaxConnections() int32 {
	if c.PoolMaxSize == 0 {
		return defaultDatabasePoolSize
	}
	return c.PoolMaxSize
}

// Equal compares the startup settings including the order of the numbered replica pools.
func (c Database) Equal(other Database) bool {
	a, b := c.PostgreSQL, other.PostgreSQL
	return c.Enabled == other.Enabled && a.DSN == b.DSN &&
		a.MaxConnections() == b.MaxConnections() && slices.Equal(a.ReplicaDSN, b.ReplicaDSN)
}

func (c Database) Validate() error {
	pg := c.PostgreSQL
	if pg.PoolMaxSize < 0 {
		return errors.New("database.postgresql.pool_max_size must be non-negative")
	}
	if !c.Enabled {
		return nil
	}
	if strings.TrimSpace(pg.DSN) == "" {
		return errors.New("database.postgresql.dsn is required when database.enabled is true")
	}
	if _, err := pgxpool.ParseConfig(pg.DSN); err != nil {
		return errors.New("database.postgresql.dsn is invalid")
	}
	for i, dsn := range pg.ReplicaDSN {
		if strings.TrimSpace(dsn) == "" {
			return fmt.Errorf("database.postgresql.replica_dsn[%d] is required", i)
		}
		if _, err := pgxpool.ParseConfig(dsn); err != nil {
			return fmt.Errorf("database.postgresql.replica_dsn[%d] is invalid", i)
		}
	}
	return nil
}
