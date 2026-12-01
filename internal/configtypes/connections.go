// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

type Connections struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" envconfig:"enabled" toml:"enabled" yaml:"enabled" doc:"Enable connection listing on the server API. Requires a restart."`
}
