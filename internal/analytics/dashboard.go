// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

var (
	ErrInvalidQuery   = errors.New("invalid analytics query")
	ErrExportDisabled = errors.New("analytics view unavailable")
	ErrQueryBusy      = errors.New("analytics query capacity reached")
	errDashboardRead  = errors.New("could not read analytics")
)

type Query struct {
	From       time.Time `json:"from"`
	To         time.Time `json:"to"`
	Metric     string    `json:"metric,omitempty"`
	User       string    `json:"user,omitempty"`
	Channel    string    `json:"channel,omitempty"`
	Client     string    `json:"client,omitempty"`
	Namespace  string    `json:"namespace,omitempty"`
	Op         string    `json:"op,omitempty"`
	LabelKey   string    `json:"label_key,omitempty"`
	LabelValue string    `json:"label_value,omitempty"`
	Order      string    `json:"order,omitempty"`
	Noise      string    `json:"noise,omitempty"`
	Code       *uint32   `json:"code,omitempty"`
	Limit      int       `json:"limit,omitempty"`
}

type Point struct {
	Time   time.Time `json:"time"`
	Series string    `json:"series"`
	Value  float64   `json:"value"`
}

type Rank struct {
	Name   string    `json:"name"`
	Group  string    `json:"group,omitempty"`
	Total  float64   `json:"total"`
	Peak   float64   `json:"peak"`
	Points []float64 `json:"points"`
}

type Event struct {
	Time       time.Time `json:"time"`
	Client     string    `json:"client"`
	User       string    `json:"user"`
	Channel    string    `json:"channel"`
	Op         string    `json:"op"`
	Method     string    `json:"method"`
	Namespace  string    `json:"namespace"`
	Node       string    `json:"node"`
	Error      uint32    `json:"error"`
	Disconnect uint32    `json:"disconnect"`
	Duration   uint64    `json:"duration"`
}

type Profile struct {
	Client      string            `json:"client"`
	User        string            `json:"user"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Transport   string            `json:"transport"`
	Node        string            `json:"node"`
	ConnectedAt time.Time         `json:"connected_at"`
	LatencyP95  float64           `json:"latency_p95"`
	Labels      map[string]string `json:"labels,omitempty"`
	Tail        bool              `json:"tail"`
}

type Result struct {
	Points        []Point            `json:"points"`
	Ranks         []Rank             `json:"ranks"`
	Events        []Event            `json:"events"`
	Profiles      []Profile          `json:"profiles"`
	Summary       map[string]float64 `json:"summary"`
	Partial       bool               `json:"partial"`
	Truncated     bool               `json:"truncated"`
	BucketSeconds int                `json:"bucket_seconds"`
	Namespace     string             `json:"namespace,omitempty"`
}

// Zeroes represent missing event counts only in retained buckets. Sampled
// metrics remain sparse, since a missing sample cannot establish a zero gauge.
type dashboard struct {
	*Store
	ctx context.Context
	q   Query
	now time.Time
	Result
}

func (s *Store) Query(ctx context.Context, view string, q Query) (Result, error) {
	now := time.Now().UTC().Truncate(time.Second)
	if err := validateQuery(view, &q, now); err != nil {
		return Result{}, err
	}
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return Result{}, ErrQueryBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
		"max_execution_time": 6, "max_rows_to_read": 10000000, "max_bytes_to_read": 536870912,
		"max_memory_usage": 268435456, "max_result_bytes": 33554432, "max_threads": 2, "skip_unavailable_shards": 0,
	}))
	d := dashboard{Store: s, ctx: ctx, q: q, now: now, Result: Result{BucketSeconds: bucketSeconds(q.To.Sub(q.From)), Summary: map[string]float64{}, Points: []Point{}, Ranks: []Rank{}, Events: []Event{}, Profiles: []Profile{}}}
	var err error
	switch view {
	case "trends":
		err = d.trend(q.Metric)
	case "leaderboard":
		err = d.leaderboard(q.Metric, "")
	case "user", "channel", "connection":
		err = d.explorer(view)
	case "recorder", "export":
		if !s.config.FlightRecorderEnabled() {
			return Result{}, ErrExportDisabled
		}
		err = d.timeline(view)
	}
	if err != nil {
		if errors.Is(err, ErrInvalidQuery) || errors.Is(err, ErrExportDisabled) {
			return Result{}, err
		}
		return Result{}, errDashboardRead
	}
	return d.Result, nil
}

func validateQuery(view string, q *Query, now time.Time) error {
	if !validDateTime(q.From) || !validDateTime(q.To) || q.From.Nanosecond() != 0 || q.To.Nanosecond() != 0 || !q.To.After(q.From) || q.To.Sub(q.From) > 30*24*time.Hour || q.To.After(now.Add(time.Minute)) {
		return ErrInvalidQuery
	}
	q.From, q.To = q.From.UTC(), q.To.UTC()
	for _, v := range []string{q.User, q.Channel, q.Client, q.Namespace, q.Op, q.LabelKey, q.LabelValue} {
		if len(v) > maxTextBytes || strings.ContainsAny(v, "\r\n\x00") {
			return ErrInvalidQuery
		}
	}
	isChart := view == "trends" || view == "leaderboard"
	if !isChart && (q.Metric != "" || q.Op != "" || q.Namespace != "" || q.LabelKey != "" || q.LabelValue != "" || q.Code != nil) {
		return ErrInvalidQuery
	}
	if view != "leaderboard" && q.Order != "" || q.Order != "" && q.Order != "total" && q.Order != "peak" {
		return ErrInvalidQuery
	}
	if q.Noise != "" && (view != "recorder" && view != "export" || q.Noise != "errors" && q.Noise != "lifecycle" && q.Noise != "important") {
		return ErrInvalidQuery
	}
	if q.LabelKey == "" && q.LabelValue != "" || q.LabelKey != "" && credentialKey(q.LabelKey) {
		return ErrInvalidQuery
	}
	defaultLimit, maxLimit := 100, 500
	switch view {
	case "trends":
		defaultLimit, maxLimit = 10, 20
	case "leaderboard":
		defaultLimit, maxLimit = 10, 10
	case "user":
		if q.User == "" || q.Channel != "" || q.Client != "" {
			return ErrInvalidQuery
		}
	case "channel":
		if q.Channel == "" || q.User != "" || q.Client != "" {
			return ErrInvalidQuery
		}
	case "connection":
		if q.Client == "" || q.User != "" || q.Channel != "" {
			return ErrInvalidQuery
		}
	case "export", "recorder":
		if q.Channel != "" || (q.User == "") == (q.Client == "") {
			return ErrInvalidQuery
		}
		if view == "export" {
			defaultLimit, maxLimit = 5000, 5000
		}
	default:
		return ErrInvalidQuery
	}
	if q.Limit == 0 {
		q.Limit = defaultLimit
	}
	if q.Limit < 1 || q.Limit > maxLimit {
		return ErrInvalidQuery
	}
	return nil
}

func bucketSeconds(span time.Duration) int {
	switch {
	case span <= 3*time.Hour:
		return 60
	case span <= 12*time.Hour:
		return 300
	case span <= 48*time.Hour:
		return 900
	case span <= 7*24*time.Hour:
		return 3600
	default:
		return 21600
	}
}

func (d *dashboard) table(kind string) string {
	if d.deployment.cluster != "" {
		kind += "_distributed"
	}
	return d.deployment.qualified(kind)
}

func (d *dashboard) enabled(kind string) bool { _, ok := d.inserts[kind]; return ok }
func (d *dashboard) hidden(field string) bool { _, ok := d.privacy.suppressed[field]; return ok }

type selection struct {
	where string
	args  []any
	from  time.Time
}

func (d *dashboard) selection(kind string) (selection, error) {
	return d.selectRange(kind, d.q.From)
}
func (d *dashboard) selectRange(kind string, from time.Time) (selection, error) {
	if !d.enabled(kind) {
		return selection{}, ErrExportDisabled
	}
	opts, _ := d.config.Export.Options(kind)
	cut := retentionCutoff(d.now, opts)
	if from.Before(cut) {
		from = cut
		d.Partial = true
	}
	// Calendar TTLs cannot always be inverted by subtracting a month
	// (for example several January dates expire on February 28).
	// Use precisely the same expiration expression as the MergeTree DDL.
	interval, _ := opts.SQLInterval()
	s := selection{
		where: "scope = ? AND time >= ? AND time < ? AND time + INTERVAL " + interval + " > ?",
		args:  []any{deploymentScope, from, d.q.To, d.now}, from: from,
	}
	for _, f := range []struct{ name, value string }{{"user", d.q.User}, {"channel", d.q.Channel}, {"client", d.q.Client}, {"namespace", d.q.Namespace}, {"op", d.q.Op}} {
		if f.value == "" {
			continue
		}
		if !hasColumn(kind, f.name) || d.hidden(f.name) {
			return selection{}, ErrInvalidQuery
		}
		s.where += " AND " + f.name + " = ?"
		s.args = append(s.args, f.value)
	}
	if d.q.Code != nil {
		field := "error"
		if d.q.Metric == "disconnects_by_code" {
			field = "disconnect"
		}
		if kind != "operations" || d.hidden(field) {
			return selection{}, ErrInvalidQuery
		}
		s.where += " AND " + field + " = ?"
		s.args = append(s.args, *d.q.Code)
	}
	if d.q.LabelKey != "" {
		if !hasColumn(kind, "labels") || d.hidden("labels") {
			return selection{}, ErrInvalidQuery
		}
		s.where += " AND mapContains(labels, ?)"
		s.args = append(s.args, d.q.LabelKey)
		if d.q.LabelValue != "" {
			s.where += " AND labels[?] = ?"
			s.args = append(s.args, d.q.LabelKey, d.q.LabelValue)
		}
	}
	return s, nil
}

func hasColumn(kind, field string) bool {
	for _, c := range schemas[kind].columns {
		if c.name == field {
			return true
		}
	}
	return false
}

// SQLInterval has already validated the unit and count. Calendar subtraction
// clamps the day at month end, matching ClickHouse toIntervalMonth.
func retentionCutoff(now time.Time, opts configtypes.AnalyticsExportOptions) time.Time {
	interval, _ := opts.SQLInterval()
	count, unit, _ := strings.Cut(interval, " ")
	n, _ := strconv.Atoi(count)
	switch unit {
	case "SECOND":
		return now.Add(-time.Duration(n) * time.Second)
	case "MINUTE":
		return now.Add(-time.Duration(n) * time.Minute)
	case "HOUR":
		return now.Add(-time.Duration(n) * time.Hour)
	case "DAY":
		return now.AddDate(0, 0, -n)
	case "WEEK":
		return now.AddDate(0, 0, -7*n)
	case "QUARTER":
		n *= 3
	case "YEAR":
		n *= 12
	}
	first := time.Date(now.Year(), now.Month(), 1, now.Hour(), now.Minute(), now.Second(), 0, time.UTC).AddDate(0, -n, 0)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(now.Day(), last)-1)
}
