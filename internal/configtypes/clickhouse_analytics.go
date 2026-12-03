// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ClickHouseAnalytics holds native ClickHouse connectivity and analytics settings.
type ClickHouseAnalytics struct {
	Enabled                  bool                  `mapstructure:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" envconfig:"enabled" expose:"full" doc:"Enables the ClickHouse analytics integration."`
	ClickHouseDSN            []string              `mapstructure:"clickhouse_dsn" json:"clickhouse_dsn" yaml:"clickhouse_dsn" toml:"clickhouse_dsn" envconfig:"clickhouse_dsn" doc:"Native TCP connection addresses for the ClickHouse deployment."`
	ClickHouseDatabase       string                `mapstructure:"clickhouse_database" json:"clickhouse_database" yaml:"clickhouse_database" toml:"clickhouse_database" envconfig:"clickhouse_database" expose:"full" doc:"Precreated ClickHouse database name. When empty, use the database in the native TCP DSN path."`
	ClickHouseCluster        string                `mapstructure:"clickhouse_cluster" json:"clickhouse_cluster" yaml:"clickhouse_cluster" toml:"clickhouse_cluster" envconfig:"clickhouse_cluster" expose:"full" doc:"Optional ClickHouse cluster name."`
	TLS                      TLSConfig             `mapstructure:"tls" json:"tls" yaml:"tls" toml:"tls" envconfig:"tls" doc:"TLS settings for native ClickHouse connections."`
	SkipSchemaInitialization bool                  `mapstructure:"skip_schema_initialization" json:"skip_schema_initialization" yaml:"skip_schema_initialization" toml:"skip_schema_initialization" envconfig:"skip_schema_initialization" expose:"full" doc:"Use tables provisioned separately."`
	SkipPingOnStart          bool                  `mapstructure:"skip_ping_on_start" json:"skip_ping_on_start" yaml:"skip_ping_on_start" toml:"skip_ping_on_start" envconfig:"skip_ping_on_start" expose:"full" doc:"Skip the startup ClickHouse ping."`
	Snapshots                SnapshotOptions       `mapstructure:"snapshots" json:"snapshots" yaml:"snapshots" toml:"snapshots" envconfig:"snapshots" doc:"Beta connection and channel snapshot storage."`
	Export                   AnalyticsExports      `mapstructure:"export" json:"export" yaml:"export" toml:"export" envconfig:"export" doc:"Settings for each optional event export."`
	FlightRecorder           FlightRecorderOptions `mapstructure:"flight_recorder" json:"flight_recorder" yaml:"flight_recorder" toml:"flight_recorder" envconfig:"flight_recorder" doc:"Experimental Cedrazeka flight recorder settings."`
	SuppressFields           []string              `mapstructure:"suppress_fields" json:"suppress_fields" yaml:"suppress_fields" toml:"suppress_fields" envconfig:"suppress_fields" doc:"Analytics columns to clear before enqueue, excluding time and scope."`
}

// FlightRecorderOptions configures the experimental Cedrazeka flight recorder.
type FlightRecorderOptions struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" envconfig:"enabled" expose:"full" doc:"Enables the experimental Cedrazeka flight recorder when the operations export is enabled."`
}

// FlightRecorderEnabled reports whether the recorder can read stored operations.
func (cfg ClickHouseAnalytics) FlightRecorderEnabled() bool {
	return cfg.Enabled && cfg.Export.Operations.Enabled && cfg.FlightRecorder.Enabled
}

type SnapshotOptions struct {
	Enabled bool   `mapstructure:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" envconfig:"enabled" expose:"full" doc:"Enables cluster snapshots."`
	TTL     string `mapstructure:"ttl" json:"ttl" yaml:"ttl" toml:"ttl" envconfig:"ttl" default:"14 DAY" expose:"full" doc:"Retention for a newly created snapshot."`
}

var clickHouseIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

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
	if err := cfg.ValidateConnectivity(); err != nil {
		return err
	}
	_, err := cfg.Snapshots.Retention()
	return err
}

// DatabaseName resolves the database used for native authentication and qualified table names.
func (cfg ClickHouseAnalytics) DatabaseName() (string, error) {
	native, err := cfg.NativeConnection()
	return native.Database, err
}

func (cfg ClickHouseAnalytics) ValidateConnectivity() error {
	_, err := cfg.NativeConnection()
	return err
}

// ClickHouseNativeConnection holds validated options common to all native endpoints.
type ClickHouseNativeConnection struct {
	Database  string
	Addresses []string
	Username  string
	Password  string
}

// NativeConnection validates and resolves the settings for one connection pool.
func (cfg ClickHouseAnalytics) NativeConnection() (ClickHouseNativeConnection, error) {
	var native ClickHouseNativeConnection
	if cfg.ClickHouseDatabase != "" && !clickHouseIdentifier.MatchString(cfg.ClickHouseDatabase) {
		return native, errors.New("invalid clickhouse_analytics.clickhouse_database identifier")
	}
	if cfg.ClickHouseCluster != "" && !clickHouseIdentifier.MatchString(cfg.ClickHouseCluster) {
		return native, errors.New("invalid clickhouse_analytics.clickhouse_cluster identifier")
	}
	if len(cfg.ClickHouseDSN) == 0 || len(cfg.ClickHouseDSN) > 64 {
		return native, errors.New("clickhouse_analytics requires 1 to 64 native ClickHouse addresses")
	}
	if cfg.ClickHouseCluster == "" && len(cfg.ClickHouseDSN) != 1 {
		return native, errors.New("standalone ClickHouse requires exactly one address")
	}
	var fallback string
	native.Addresses = make([]string, 0, len(cfg.ClickHouseDSN))
	for i, raw := range cfg.ClickHouseDSN {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "tcp" || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
			return ClickHouseNativeConnection{}, fmt.Errorf("invalid native ClickHouse address %d", i+1)
		}
		_, port, err := net.SplitHostPort(u.Host)
		n, perr := strconv.ParseUint(port, 10, 16)
		if err != nil || perr != nil || n == 0 {
			return ClickHouseNativeConnection{}, fmt.Errorf("invalid native ClickHouse port at address %d", i+1)
		}
		database := strings.TrimPrefix(u.Path, "/")
		if database != "" && !clickHouseIdentifier.MatchString(database) {
			return ClickHouseNativeConnection{}, fmt.Errorf("invalid native ClickHouse database identifier at address %d", i+1)
		}
		if cfg.ClickHouseDatabase == "" && database != "" {
			if fallback != "" && database != fallback {
				return ClickHouseNativeConnection{}, errors.New("native ClickHouse failover addresses require the same database")
			}
			fallback = database
		}
		username := u.User.Username()
		password, _ := u.User.Password()
		if i > 0 && (username != native.Username || password != native.Password) {
			return ClickHouseNativeConnection{}, errors.New("native ClickHouse failover addresses require the same credentials")
		}
		native.Username, native.Password = username, password
		native.Addresses = append(native.Addresses, u.Host)
	}
	native.Database = cfg.ClickHouseDatabase
	if native.Database == "" {
		native.Database = fallback
	}
	if native.Database == "" {
		return ClickHouseNativeConnection{}, errors.New("clickhouse_analytics requires clickhouse_database or a database in the native ClickHouse DSN path")
	}
	return native, nil
}
