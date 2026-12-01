// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

type UserStatus struct {
	Enabled          bool            `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables Redis-backed user activity and online status."`
	DisableForClient bool            `mapstructure:"disable_for_client" json:"disable_for_client" envconfig:"disable_for_client" yaml:"disable_for_client" toml:"disable_for_client" doc:"Returns a not available error from the client update_user_status RPC."`
	ExpireInterval   Duration        `mapstructure:"expire_interval" json:"expire_interval" envconfig:"expire_interval" yaml:"expire_interval" toml:"expire_interval" default:"720h" doc:"How long to retain user status after each update. Default <<720h>>."`
	StateRegex       string          `mapstructure:"state_regex" json:"state_regex" envconfig:"state_regex" yaml:"state_regex" toml:"state_regex" doc:"Optional regular expression for custom user status states sent through the server API."`
	StorageType      string          `mapstructure:"storage_type" json:"storage_type" envconfig:"storage_type" yaml:"storage_type" toml:"storage_type" default:"redis" doc:"User status storage backend. Supports <<redis>>."`
	Redis            UserStatusRedis `mapstructure:"redis" json:"redis" envconfig:"redis" yaml:"redis" toml:"redis" doc:"Configures Redis storage for user status."`
}

type UserStatusRedis struct {
	RedisPrefixed   `mapstructure:",squash" yaml:",inline"`
	ReuseFromEngine bool `mapstructure:"reuse_from_engine" json:"reuse_from_engine" envconfig:"reuse_from_engine" yaml:"reuse_from_engine" toml:"reuse_from_engine" doc:"Use the configured Redis engine's connection settings and prefix."`
}
