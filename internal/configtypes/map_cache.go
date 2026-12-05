// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import "time"

// MapBrokerCache configures a node-local cache in front of a map broker.
type MapBrokerCache struct {
	Enabled         bool     `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables the node-local cache for map subscriptions."`
	MaxChannels     int      `mapstructure:"max_channels" json:"max_channels" envconfig:"max_channels" yaml:"max_channels" toml:"max_channels" default:"10000" doc:"Maximum cached channels per node. Set to <<-1>> to disable eviction based on channel count. Default <<10000>>."`
	IdleTimeout     Duration `mapstructure:"idle_timeout" json:"idle_timeout" envconfig:"idle_timeout" yaml:"idle_timeout" toml:"idle_timeout" default:"5m" doc:"Evict cached channels unused for this duration. Positive durations must be at least <<1s>>. Negative durations disable idle eviction. Default <<5m>>."`
	SyncInterval    Duration `mapstructure:"sync_interval" json:"sync_interval" envconfig:"sync_interval" yaml:"sync_interval" toml:"sync_interval" default:"30s" doc:"Interval between reconciliations with the backend to recover missed publications. Default <<30s>>."`
	SyncConcurrency int      `mapstructure:"sync_concurrency" json:"sync_concurrency" envconfig:"sync_concurrency" yaml:"sync_concurrency" toml:"sync_concurrency" default:"64" doc:"Maximum parallel cache reconciliation workers. Default <<64>>."`
	SyncBatchSize   int      `mapstructure:"sync_batch_size" json:"sync_batch_size" envconfig:"sync_batch_size" yaml:"sync_batch_size" toml:"sync_batch_size" default:"1000" doc:"Maximum entries per cache reconciliation batch. Default <<1000>>."`
	LoadTimeout     Duration `mapstructure:"load_timeout" json:"load_timeout" envconfig:"load_timeout" yaml:"load_timeout" toml:"load_timeout" default:"5s" doc:"Timeout for the initial cache load from the backend. Default <<5s>>."`
	StreamSize      int      `mapstructure:"stream_size" json:"stream_size" envconfig:"stream_size" yaml:"stream_size" toml:"stream_size" default:"1000" doc:"Maximum cached stream entries when the namespace does not set map.stream_size. Default <<1000>>."`
}

// WithDefaults returns the effective cache options, including defaults for
// explicit zeros from configuration files and environment overrides.
func (c MapBrokerCache) WithDefaults() MapBrokerCache {
	if c.MaxChannels == 0 {
		c.MaxChannels = 10000
	}
	if c.IdleTimeout == 0 {
		c.IdleTimeout = Duration(5 * time.Minute)
	}
	if c.SyncInterval == 0 {
		c.SyncInterval = Duration(30 * time.Second)
	}
	if c.SyncConcurrency == 0 {
		c.SyncConcurrency = 64
	}
	if c.SyncBatchSize == 0 {
		c.SyncBatchSize = 1000
	}
	if c.LoadTimeout == 0 {
		c.LoadTimeout = Duration(5 * time.Second)
	}
	if c.StreamSize == 0 {
		c.StreamSize = 1000
	}
	return c
}

// FullStateInterval returns the effective tick interval for a full-state stream.
func (c MapConfig) FullStateInterval() time.Duration {
	if c.FullStateTickInterval == 0 {
		return 250 * time.Millisecond
	}
	return c.FullStateTickInterval.ToDuration()
}
