// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

// AdminAudit configures where admin audit events are written.
type AdminAudit struct {
	Log        AdminAuditLog        `mapstructure:"log" json:"log" envconfig:"log" yaml:"log" toml:"log" doc:"Process log for admin audit events."`
	PostgreSQL AdminAuditPostgreSQL `mapstructure:"postgresql" json:"postgresql" envconfig:"postgresql" yaml:"postgresql" toml:"postgresql" doc:"Optional durable storage for admin audit events."`
}

// AdminAuditLog configures the process log sink.
type AdminAuditLog struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" default:"false" expose:"full" doc:"Writes admin audit events to the process log independently of the configured log level."`
}

// AdminAuditPostgreSQL configures the durable store.
type AdminAuditPostgreSQL struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" default:"false" expose:"full" doc:"Also writes admin audit events to the shared PostgreSQL database. Requires admin.audit.log.enabled and database.enabled."`
}
