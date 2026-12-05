// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

type Singleflight struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" envconfig:"enabled" toml:"enabled" yaml:"enabled" doc:"Coalesces concurrent identical history (including recovery), presence, and presence stats reads on the same node. Default false. Requires a restart."`
}
