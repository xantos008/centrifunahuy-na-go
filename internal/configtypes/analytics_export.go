// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	AnalyticsConnections   = "connections"
	AnalyticsSubscriptions = "subscriptions"
	AnalyticsOperations    = "operations"
	AnalyticsPublications  = "publications"
	AnalyticsNotifications = "notifications"
)

var analyticsKinds = [...]string{
	AnalyticsConnections, AnalyticsSubscriptions, AnalyticsOperations, AnalyticsPublications, AnalyticsNotifications,
}

// AnalyticsExports configures the five independently enabled event exports.
type AnalyticsExports struct {
	Connections   AnalyticsConnectionsExport  `mapstructure:"connections" json:"connections" yaml:"connections" toml:"connections" envconfig:"connections" doc:"Periodic connection analytics export."`
	Subscriptions AnalyticsUserExport         `mapstructure:"subscriptions" json:"subscriptions" yaml:"subscriptions" toml:"subscriptions" envconfig:"subscriptions" doc:"Periodic subscription analytics export."`
	Operations    AnalyticsUserExport         `mapstructure:"operations" json:"operations" yaml:"operations" toml:"operations" envconfig:"operations" doc:"Client operation analytics export."`
	Publications  AnalyticsPublicationsExport `mapstructure:"publications" json:"publications" yaml:"publications" toml:"publications" envconfig:"publications" doc:"Channel publication analytics export."`
	Notifications AnalyticsExportOptions      `mapstructure:"notifications" json:"notifications" yaml:"notifications" toml:"notifications" envconfig:"notifications" doc:"Push notification analytics export."`
}

type AnalyticsConnectionsExport struct {
	AnalyticsUserExport `mapstructure:",squash" yaml:",inline"`
	HTTPHeaders         []string `mapstructure:"http_headers" json:"http_headers" yaml:"http_headers" toml:"http_headers" envconfig:"http_headers" doc:"HTTP header names to export, matched case-insensitively."`
	GRPCMetadata        []string `mapstructure:"grpc_metadata" json:"grpc_metadata" yaml:"grpc_metadata" toml:"grpc_metadata" envconfig:"grpc_metadata" doc:"Lowercase gRPC metadata keys to export."`
}

type AnalyticsUserExport struct {
	AnalyticsExportOptions `mapstructure:",squash" yaml:",inline"`
	ExportUsers            []string `mapstructure:"export_users" json:"export_users" yaml:"export_users" toml:"export_users" envconfig:"export_users" doc:"Exact user IDs to export. The empty list exports all users."`
}

type AnalyticsPublicationsExport struct {
	AnalyticsExportOptions `mapstructure:",squash" yaml:",inline"`
	ExportChannels         []string `mapstructure:"export_channels" json:"export_channels" yaml:"export_channels" toml:"export_channels" envconfig:"export_channels" doc:"Exact channel names to export. The empty list exports all channels."`
}

type AnalyticsExportOptions struct {
	Enabled       bool     `mapstructure:"enabled" json:"enabled" yaml:"enabled" toml:"enabled" envconfig:"enabled" expose:"full" doc:"Enables this export."`
	MaxBufferSize int      `mapstructure:"max_buffer_size" json:"max_buffer_size" yaml:"max_buffer_size" toml:"max_buffer_size" envconfig:"max_buffer_size" default:"1000000" expose:"full" doc:"Maximum buffered rows for this export."`
	FlushInterval Duration `mapstructure:"flush_interval" json:"flush_interval" yaml:"flush_interval" toml:"flush_interval" envconfig:"flush_interval" default:"10s" expose:"full" doc:"Interval between export flushes."`
	FlushSize     int      `mapstructure:"flush_size" json:"flush_size" yaml:"flush_size" toml:"flush_size" envconfig:"flush_size" default:"100000" expose:"full" doc:"Maximum rows per insert batch."`
	TTL           string   `mapstructure:"ttl" json:"ttl" yaml:"ttl" toml:"ttl" envconfig:"ttl" default:"7 DAY" doc:"Retention for newly provisioned tables, as a positive count and ClickHouse interval unit."`
}

// Options returns effective tuning for a known export, including defaults for
// config values constructed directly by callers.
func (e AnalyticsExports) Options(kind string) (AnalyticsExportOptions, bool) {
	switch kind {
	case AnalyticsConnections:
		return e.Connections.AnalyticsExportOptions.withDefaults(), true
	case AnalyticsSubscriptions:
		return e.Subscriptions.AnalyticsExportOptions.withDefaults(), true
	case AnalyticsOperations:
		return e.Operations.AnalyticsExportOptions.withDefaults(), true
	case AnalyticsPublications:
		return e.Publications.AnalyticsExportOptions.withDefaults(), true
	case AnalyticsNotifications:
		return e.Notifications.withDefaults(), true
	default:
		return AnalyticsExportOptions{}, false
	}
}

func (e AnalyticsExports) EnabledKinds() []string {
	var kinds []string
	for _, kind := range analyticsKinds {
		if options, _ := e.Options(kind); options.Enabled {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func (e AnalyticsExportOptions) withDefaults() AnalyticsExportOptions {
	if e.MaxBufferSize == 0 {
		e.MaxBufferSize = 1_000_000
	}
	if e.FlushInterval == 0 {
		e.FlushInterval = Duration(10 * time.Second)
	}
	if e.FlushSize == 0 {
		e.FlushSize = 100_000
	}
	if e.TTL == "" {
		e.TTL = "7 DAY"
	}
	return e
}

// SQLInterval returns a validated SQL interval literal. Callers must never
// interpolate the raw TTL setting into a statement.
func (e AnalyticsExportOptions) SQLInterval() (string, error) {
	invalid := errors.New("invalid analytics export ttl")
	if e.TTL == "" {
		return "7 DAY", nil
	}
	countAndUnit := strings.Fields(strings.ToUpper(e.TTL))
	if len(countAndUnit) != 2 {
		return "", invalid
	}
	count, err := strconv.ParseUint(countAndUnit[0], 10, 32)
	if err != nil || count == 0 {
		return "", invalid
	}
	unit := strings.TrimSuffix(countAndUnit[1], "S")
	var maximum uint64
	switch unit {
	case "SECOND":
		maximum = 10 * 365 * 24 * 60 * 60
	case "MINUTE":
		maximum = 10 * 365 * 24 * 60
	case "HOUR":
		maximum = 10 * 365 * 24
	case "DAY":
		maximum = 10 * 365
	case "WEEK":
		maximum = 10 * 365 / 7
	case "MONTH":
		maximum = 10 * 12
	case "QUARTER":
		maximum = 10 * 4
	case "YEAR":
		maximum = 10
	default:
		return "", invalid
	}
	if count > maximum {
		return "", invalid
	}
	return strconv.FormatUint(count, 10) + " " + unit, nil
}

// ValidateExports validates only event export settings. Connectivity and
// snapshot validation are independent.
func (c ClickHouseAnalytics) ValidateExports() error {
	for _, kind := range analyticsKinds {
		options, _ := c.Export.Options(kind)
		if _, err := options.SQLInterval(); err != nil {
			return fmt.Errorf("invalid clickhouse_analytics.export.%s.ttl", kind)
		}
		if options.MaxBufferSize < 0 || options.FlushInterval < 0 || options.FlushSize < 0 {
			return fmt.Errorf("invalid clickhouse_analytics.export.%s batch settings", kind)
		}
	}
	for _, name := range c.Export.Connections.HTTPHeaders {
		if !validAnalyticsHeader(name, false) {
			return errors.New("invalid clickhouse_analytics.export.connections.http_headers entry")
		}
	}
	for _, name := range c.Export.Connections.GRPCMetadata {
		if !validAnalyticsHeader(name, true) {
			return errors.New("invalid clickhouse_analytics.export.connections.grpc_metadata entry")
		}
	}
	for _, field := range c.SuppressFields {
		switch field {
		case "client", "user", "name", "version", "transport", "headers", "metadata", "labels", "latency",
			"node", "protocol", "connected_at", "channel", "namespace", "op", "method", "error", "disconnect",
			"duration", "uid", "source", "size", "provider", "type", "recipient", "device_id", "platform",
			"msg_id", "status", "error_message", "error_code":
		default:
			return errors.New("invalid clickhouse_analytics.suppress_fields entry")
		}
	}
	return nil
}

func validAnalyticsHeader(name string, grpc bool) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, c := range name {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		if !grpc && ((c >= 'A' && c <= 'Z') || strings.ContainsRune("!#$%&'*+^`|~", c)) {
			continue
		}
		return false
	}
	return true
}
