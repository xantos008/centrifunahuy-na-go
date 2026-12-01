// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

// Revocation configures one access revocation feature.
type Revocation struct {
	Enabled     bool          `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables this access revocation feature in memory. Selecting persistent storage also enables the feature."`
	StorageType string        `mapstructure:"storage_type" json:"storage_type" envconfig:"storage_type" yaml:"storage_type" toml:"storage_type" default:"memory" doc:"Storage backend: <<memory>>, <<redis>> or <<database>>."`
	Redis       RedisPrefixed `mapstructure:"redis" json:"redis" envconfig:"redis" yaml:"redis" toml:"redis" doc:"Dedicated configuration for one Redis shard."`
}

// Active reports whether this feature was enabled or assigned a persistent store.
func (c Revocation) Active() bool {
	return c.Enabled || c.StorageType == "redis" || c.StorageType == "database"
}

// Database configures the shared database for persistent features.
type Database struct {
	Enabled    bool               `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables the shared feature database."`
	PostgreSQL DatabasePostgreSQL `mapstructure:"postgresql" json:"postgresql" envconfig:"postgresql" yaml:"postgresql" toml:"postgresql" doc:"PostgreSQL connection configuration for the shared feature database."`
}

type DatabasePostgreSQL struct {
	DSN string `mapstructure:"dsn" json:"dsn" envconfig:"dsn" yaml:"dsn" toml:"dsn" expose:"url" doc:"PostgreSQL connection string for the shared feature database."`
}
