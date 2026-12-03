// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/config/envconfig"
)

func TestAnalyticsExportOptions(t *testing.T) {
	var exports AnalyticsExports
	exports.Connections.Enabled = true
	exports.Operations.Enabled = true
	exports.Notifications.Enabled = true
	exports.Operations.FlushSize = 9
	exports.Operations.TTL = "30 days"
	exports.Operations.FlushInterval = Duration(time.Second)
	if kinds := exports.EnabledKinds(); !reflect.DeepEqual(kinds, []string{
		AnalyticsConnections, AnalyticsOperations, AnalyticsNotifications,
	}) {
		t.Fatalf("unexpected enabled kinds: %v", kinds)
	}
	defaults, ok := exports.Options(AnalyticsConnections)
	if !ok || !defaults.Enabled || defaults.MaxBufferSize != 1_000_000 ||
		defaults.FlushSize != 100_000 || defaults.FlushInterval.ToDuration() != 10*time.Second ||
		defaults.TTL != "7 DAY" {
		t.Fatalf("unexpected default options: %+v", defaults)
	}
	ops, ok := exports.Options(AnalyticsOperations)
	interval, err := ops.SQLInterval()
	if !ok || err != nil || interval != "30 DAY" || ops.FlushSize != 9 || ops.FlushInterval.ToDuration() != time.Second {
		t.Fatalf("unexpected operations options: %+v, %q, %v", ops, interval, err)
	}
	if _, ok := exports.Options("arbitrary_table"); ok {
		t.Fatal("unknown export accepted")
	}
}

func TestAnalyticsExportEnvironment(t *testing.T) {
	var cfg struct {
		ClickHouseAnalytics ClickHouseAnalytics `envconfig:"clickhouse_analytics"`
	}
	t.Setenv("ANALYTICS_FIXTURE_CLICKHOUSE_ANALYTICS_EXPORT_CONNECTIONS_ENABLED", "true")
	t.Setenv("ANALYTICS_FIXTURE_CLICKHOUSE_ANALYTICS_EXPORT_CONNECTIONS_EXPORT_USERS", "fixture-a fixture-b")
	t.Setenv("ANALYTICS_FIXTURE_CLICKHOUSE_ANALYTICS_EXPORT_CONNECTIONS_HTTP_HEADERS", "User-Agent Origin")
	t.Setenv("ANALYTICS_FIXTURE_CLICKHOUSE_ANALYTICS_EXPORT_CONNECTIONS_GRPC_METADATA", "x-region x-plan")
	if _, err := envconfig.Process("ANALYTICS_FIXTURE", &cfg); err != nil {
		t.Fatal(err)
	}
	got := cfg.ClickHouseAnalytics.Export.Connections
	if !got.Enabled || !reflect.DeepEqual(got.ExportUsers, []string{"fixture-a", "fixture-b"}) ||
		!reflect.DeepEqual(got.HTTPHeaders, []string{"User-Agent", "Origin"}) ||
		!reflect.DeepEqual(got.GRPCMetadata, []string{"x-region", "x-plan"}) {
		t.Fatalf("unexpected decoded environment: %+v", got)
	}
}

func TestAnalyticsExportValidation(t *testing.T) {
	cfg := ClickHouseAnalytics{SuppressFields: []string{"user", "labels", "namespace"}}
	cfg.Export.Connections.HTTPHeaders = []string{"Origin", "User-Agent", "x%-extension"}
	cfg.Export.Connections.GRPCMetadata = []string{"x.my_metadata"}
	if err := cfg.ValidateExports(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		edit func(*ClickHouseAnalytics)
		path string
	}{
		{"private ttl", func(c *ClickHouseAnalytics) { c.Export.Notifications.TTL = "2 DAY; fixture-private" }, "notifications.ttl"},
		{"private header", func(c *ClickHouseAnalytics) { c.Export.Connections.HTTPHeaders = []string{"fixture-private\r"} }, "connections.http_headers"},
		{"private metadata", func(c *ClickHouseAnalytics) { c.Export.Connections.GRPCMetadata = []string{"Fixture-private"} }, "connections.grpc_metadata"},
		{"private suppression", func(c *ClickHouseAnalytics) { c.SuppressFields = []string{"fixture-private"} }, "suppress_fields"},
		{"reserved scope", func(c *ClickHouseAnalytics) { c.SuppressFields = []string{"scope"} }, "suppress_fields"},
		{"reserved timestamp", func(c *ClickHouseAnalytics) { c.SuppressFields = []string{"time"} }, "suppress_fields"},
		{"negative buffer", func(c *ClickHouseAnalytics) { c.Export.Subscriptions.MaxBufferSize = -1 }, "subscriptions"},
		{"negative flush size", func(c *ClickHouseAnalytics) { c.Export.Operations.FlushSize = -1 }, "operations"},
		{"negative flush interval", func(c *ClickHouseAnalytics) { c.Export.Publications.FlushInterval = -1 }, "publications"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			invalid := cfg
			tt.edit(&invalid)
			err := invalid.ValidateExports()
			if err == nil || !strings.Contains(err.Error(), tt.path) || strings.Contains(strings.ToLower(err.Error()), "fixture-private") {
				t.Fatalf("unexpected validation result: %v", err)
			}
		})
	}
}

func TestAnalyticsSQLInterval(t *testing.T) {
	for input, want := range map[string]string{
		"": "7 DAY", "02 days": "2 DAY", "\t10  YEAR ": "10 YEAR", "120 MONTHS": "120 MONTH",
		"40 quarters": "40 QUARTER", "1 week": "1 WEEK", "1 Hour": "1 HOUR", "1 minute": "1 MINUTE", "1 second": "1 SECOND",
		" ": "", "0 DAY": "", "-1 DAY": "", "11 YEAR": "", "1 M DAY": "", "1 DAY;": "", "2 DAY + 1 DAY": "",
	} {
		got, err := (AnalyticsExportOptions{TTL: input}).SQLInterval()
		if got != want || (err == nil) != (want != "") {
			t.Errorf("input %q: got %q, %v; want %q", input, got, err, want)
		}
	}
}

func FuzzAnalyticsSQLInterval(f *testing.F) {
	for _, seed := range []string{"", "7 DAY", "1 month", "1 day \x00", "1 DAY; DROP TABLE example", "-7 DAY"} {
		f.Add(seed)
	}
	canonical := regexp.MustCompile(`^[1-9][0-9]* (SECOND|MINUTE|HOUR|DAY|WEEK|MONTH|QUARTER|YEAR)$`)
	f.Fuzz(func(t *testing.T, input string) {
		result, err := (AnalyticsExportOptions{TTL: input}).SQLInterval()
		if err == nil {
			if !canonical.MatchString(result) {
				t.Fatalf("unexpected SQL literal: %q", result)
			}
			again, err := (AnalyticsExportOptions{TTL: result}).SQLInterval()
			if err != nil || again != result {
				t.Fatalf("non-idempotent canonical SQL literal: %q", result)
			}
		}
	})
}
