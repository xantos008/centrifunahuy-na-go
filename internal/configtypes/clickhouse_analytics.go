// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ClickHouseAnalytics holds native ClickHouse connectivity and the beta snapshot settings.
type ClickHouseAnalytics struct {
	Enabled                  bool            `mapstructure:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" envconfig:"enabled" expose:"full" doc:"Enables the ClickHouse analytics integration."`
	ClickHouseDSN            []string        `mapstructure:"clickhouse_dsn" json:"clickhouse_dsn" yaml:"clickhouse_dsn" toml:"clickhouse_dsn" envconfig:"clickhouse_dsn" doc:"Native TCP connection addresses for the ClickHouse deployment."`
	ClickHouseDatabase       string          `mapstructure:"clickhouse_database" json:"clickhouse_database" yaml:"clickhouse_database" toml:"clickhouse_database" envconfig:"clickhouse_database" expose:"full" doc:"Precreated ClickHouse database name."`
	ClickHouseCluster        string          `mapstructure:"clickhouse_cluster" json:"clickhouse_cluster" yaml:"clickhouse_cluster" toml:"clickhouse_cluster" envconfig:"clickhouse_cluster" expose:"full" doc:"Optional ClickHouse cluster name."`
	TLS                      TLSConfig       `mapstructure:"tls" json:"tls" yaml:"tls" toml:"tls" envconfig:"tls" doc:"TLS settings for native ClickHouse connections."`
	SkipSchemaInitialization bool            `mapstructure:"skip_schema_initialization" json:"skip_schema_initialization" yaml:"skip_schema_initialization" toml:"skip_schema_initialization" envconfig:"skip_schema_initialization" expose:"full" doc:"Use tables provisioned separately."`
	SkipPingOnStart          bool            `mapstructure:"skip_ping_on_start" json:"skip_ping_on_start" yaml:"skip_ping_on_start" toml:"skip_ping_on_start" envconfig:"skip_ping_on_start" expose:"full" doc:"Skip the startup ClickHouse ping."`
	Snapshots                SnapshotOptions `mapstructure:"snapshots" json:"snapshots" yaml:"snapshots" toml:"snapshots" envconfig:"snapshots" doc:"Beta connection and channel snapshot storage."`
}
type SnapshotOptions struct {
	Enabled bool   `mapstructure:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" envconfig:"enabled" expose:"full" doc:"Enables cluster snapshots."`
	TTL     string `mapstructure:"ttl" json:"ttl" yaml:"ttl" toml:"ttl" envconfig:"ttl" default:"14 DAY" expose:"full" doc:"Retention for a newly created snapshot."`
}

var snapshotIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

func (s SnapshotOptions) Retention() (time.Duration, error) {
	value := strings.Fields(strings.ToUpper(s.TTL))
	if len(value) == 0 && s.TTL == "" {
		return 14 * 24 * time.Hour, nil
	}
	invalid := errors.New("invalid clickhouse_analytics.snapshots.ttl")
	if len(value) != 2 {
		return 0, invalid
	}
	n, err := strconv.ParseUint(value[0], 10, 32)
	if err != nil || n == 0 {
		return 0, invalid
	}
	var unit time.Duration
	switch strings.TrimSuffix(value[1], "S") {
	case "SECOND":
		unit = time.Second
	case "MINUTE":
		unit = time.Minute
	case "HOUR":
		unit = time.Hour
	case "DAY":
		unit = 24 * time.Hour
	case "WEEK":
		unit = 7 * 24 * time.Hour
	default:
		return 0, invalid
	}
	// Keep retention and duration arithmetic bounded.
	if n > uint64((10*365*24*time.Hour)/unit) {
		return 0, invalid
	}
	return time.Duration(n) * unit, nil
}

func (cfg ClickHouseAnalytics) ValidateSnapshots() error {
	if !cfg.Snapshots.Enabled {
		return nil
	}
	if !cfg.Enabled {
		return errors.New("snapshots require clickhouse_analytics.enabled")
	}
	if !snapshotIdentifier.MatchString(cfg.ClickHouseDatabase) || cfg.ClickHouseCluster != "" && !snapshotIdentifier.MatchString(cfg.ClickHouseCluster) {
		return errors.New("invalid ClickHouse snapshot database or cluster identifier")
	}
	if len(cfg.ClickHouseDSN) == 0 || len(cfg.ClickHouseDSN) > 64 {
		return errors.New("snapshots require 1 to 64 native ClickHouse addresses")
	}
	if cfg.ClickHouseCluster == "" && len(cfg.ClickHouseDSN) != 1 {
		return errors.New("standalone ClickHouse snapshot storage requires exactly one address")
	}
	var credentials string
	for i, raw := range cfg.ClickHouseDSN {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "tcp" || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return errors.New("invalid native ClickHouse snapshot address")
		}
		_, port, err := net.SplitHostPort(u.Host)
		n, perr := strconv.ParseUint(port, 10, 16)
		if err != nil || perr != nil || n == 0 {
			return errors.New("invalid native ClickHouse snapshot port")
		}
		if i > 0 && u.User.String() != credentials {
			return errors.New("native ClickHouse failover addresses require the same credentials")
		}
		credentials = u.User.String()
	}
	_, err := cfg.Snapshots.Retention()
	return err
}
