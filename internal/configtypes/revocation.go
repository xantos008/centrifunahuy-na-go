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
