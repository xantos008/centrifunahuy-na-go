// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

const (
	PostgresMapLockBase    int64 = 4_067_067_000
	PostgresStreamLockBase int64 = 5_067_067_000
)

type PostgresBrokerScaling struct {
	Replica      PostgresReadReplicas `mapstructure:"replica" json:"replica" envconfig:"replica" yaml:"replica" toml:"replica" doc:"PostgreSQL read replicas for subscriber reads and outbox polling."`
	BrokerFanout PostgresBrokerFanout `mapstructure:"broker_fanout" json:"broker_fanout" envconfig:"broker_fanout" yaml:"broker_fanout" toml:"broker_fanout" doc:"Elect one PostgreSQL outbox reader per shard and forward live publications through Redis or NATS."`
}

type PostgresReadReplicas struct {
	Enabled bool     `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" expose:"full" doc:"Enable shard-affine reads from configured PostgreSQL replicas. Requires at least one replica DSN."`
	DSN     []string `mapstructure:"dsn" json:"dsn" envconfig:"dsn" yaml:"dsn" toml:"dsn" doc:"PostgreSQL replica connection strings in the same order on every node. Replica reads may lag writes."`
}

type PostgresBrokerFanout struct {
	Enabled            bool          `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" expose:"full" doc:"Enable PostgreSQL shard leadership and external fan-out."`
	Type               string        `mapstructure:"type" json:"type" envconfig:"type" yaml:"type" toml:"type" expose:"full" doc:"Live fan-out transport, either redis or nats."`
	Redis              RedisPrefixed `mapstructure:"redis" json:"redis" envconfig:"redis" yaml:"redis" toml:"redis" doc:"Redis connection and prefix for broker fan-out."`
	Nats               NatsPrefixed  `mapstructure:"nats" json:"nats" envconfig:"nats" yaml:"nats" toml:"nats" doc:"NATS connection and prefix for broker fan-out."`
	AdvisoryLockBaseID int64         `mapstructure:"advisory_lock_base_id" json:"advisory_lock_base_id" envconfig:"advisory_lock_base_id" yaml:"advisory_lock_base_id" toml:"advisory_lock_base_id" expose:"full" doc:"First advisory lock ID in the contiguous range assigned to this broker. Zero selects the built-in stream or map range."`
}
