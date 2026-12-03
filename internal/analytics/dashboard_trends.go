// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type trendMetric struct {
	kind, measure, series, predicate, fields string
	sampled                                  bool
}

// SQL fragments come exclusively from this catalog. All caller values are bound.
var trendCatalog = map[string]trendMetric{
	"operations":                 {"operations", "count()", "", "", "", false},
	"operations_by_type":         {"operations", "count()", "op", "", "op", false},
	"operations_by_namespace":    {"operations", "count()", "namespace", "", "namespace", false},
	"rpc_by_method":              {"operations", "count()", "method", "op = 'rpc'", "op method", false},
	"errors_by_code":             {"operations", "count()", "toString(error)", "error != 0", "error", false},
	"errors_by_op":               {"operations", "count()", "op", "error != 0", "op error", false},
	"disconnects_by_code":        {"operations", "count()", "toString(disconnect)", "op = 'disconnect'", "disconnect op", false},
	"latency_p50":                {"operations", "quantileExact(0.5)(duration)", "", "duration > 0", "duration", true},
	"latency_p95":                {"operations", "quantileExact(0.95)(duration)", "", "duration > 0", "duration", true},
	"latency_p99":                {"operations", "quantileExact(0.99)(duration)", "", "duration > 0", "duration", true},
	"latency_by_op":              {"operations", "quantileExact(0.95)(duration)", "op", "duration > 0", "duration op", true},
	"latency_by_namespace":       {"operations", "quantileExact(0.95)(duration)", "namespace", "duration > 0", "duration namespace", true},
	"connection_latency":         {"connections", "quantileExact(0.95)(latency)", "", "latency > 0", "latency", true},
	"active_connections":         {"connections", "uniqExact(client)", "", "client != ''", "client", true},
	"lifecycle":                  {"operations", "count()", "op", "op IN ('connect','disconnect')", "op", false},
	"transport":                  {"connections", "uniqExact(client)", "transport", "client != ''", "client transport", true},
	"sdk":                        {"connections", "uniqExact(client)", "concat(name, ' ', version)", "client != ''", "name version client", true},
	"nodes":                      {"connections", "uniqExact(client)", "node", "client != ''", "node client", true},
	"connections_by_label":       {"connections", "uniqExact(client)", "labels[?]", "client != ''", "labels client", true},
	"active_users":               {"connections", "uniqExact(user)", "", "user != ''", "user", true},
	"users_by_label":             {"connections", "uniqExact(user)", "labels[?]", "user != ''", "labels user", true},
	"connections_per_user":       {"connections", "uniqExact(client) / greatest(uniqExact(user),1)", "", "user != '' AND client != ''", "user client", true},
	"active_subscriptions":       {"subscriptions", "uniqExact((client,channel))", "", "client != '' AND channel != ''", "channel client", true},
	"active_channels":            {"subscriptions", "uniqExact(channel)", "", "channel != ''", "channel", true},
	"subscriptions_by_namespace": {"subscriptions", "uniqExact((client,channel))", "namespace", "client != '' AND channel != ''", "client channel namespace", true},
	"subscriptions_per_client":   {"subscriptions", "uniqExact((client,channel))/greatest(uniqExact(client),1)", "", "client != '' AND channel != ''", "client channel", true},
	"subscription_changes":       {"operations", "count()", "op", "op IN ('subscribe','unsubscribe')", "op", false},
	"publications_by_source":     {"publications", "count()", "source", "", "source", false},
	"publications_by_namespace":  {"publications", "count()", "namespace", "", "namespace", false},
	"bytes":                      {"publications", "sum(size)", "", "", "size", false},
	"bytes_by_namespace":         {"publications", "sum(size)", "namespace", "", "size namespace", false},
	"push_by_platform":           {"notifications", "count()", "platform", "", "platform", false},
	"push_funnel":                {"notifications", "count()", "status", "", "status", false},
	"push_errors":                {"notifications", "count()", "error_code", "error_code != ''", "error_code", false},
}

func (d *dashboard) bucket() string {
	return fmt.Sprintf("toStartOfInterval(time, INTERVAL %d SECOND, 'UTC')", d.BucketSeconds)
}
func (d *dashboard) width() time.Duration { return time.Duration(d.BucketSeconds) * time.Second }
func (d *dashboard) bucketCount() int {
	return int(d.q.To.Add(-time.Nanosecond).Truncate(d.width()).Sub(d.q.From.Truncate(d.width()))/d.width()) + 1
}

func (d *dashboard) trend(metric string) error {
	if metric == "delivered" {
		return d.delivered()
	}
	m, ok := trendCatalog[metric]
	if !ok {
		return ErrInvalidQuery
	}
	for _, f := range strings.Fields(m.fields) {
		if d.hidden(f) {
			return ErrExportDisabled
		}
	}
	s, err := d.selection(m.kind)
	if err != nil {
		return err
	}
	series := m.series
	var args []any
	if series == "labels[?]" {
		if d.q.LabelKey == "" {
			return ErrInvalidQuery
		}
		args = append(args, d.q.LabelKey)
	} else if d.q.LabelKey != "" && d.q.LabelValue == "" {
		return ErrInvalidQuery
	}
	if series == "" {
		series = "''"
	}
	where := s.where
	if m.predicate != "" {
		where += " AND " + m.predicate
	}
	source := d.table(m.kind) + " WHERE " + where
	measure := m.measure
	if metric == "operations" && !d.hasFilters() {
		// Matches the physical per-second count projection and also reads old
		// parts which have not yet acquired it.
		source = "(SELECT scope,time,count() AS n FROM " + source + " GROUP BY scope,time)"
		measure = "sum(n)"
	}
	grouped := "SELECT " + d.bucket() + " AS bucket," + series + " AS series,toFloat64(" + measure + ") AS amount FROM " + source + " GROUP BY bucket,series"
	args = append(args, s.args...)
	// Rank once over the entire interval, retaining the same series in every bucket.
	query := "SELECT bucket,series,amount FROM (SELECT *,dense_rank() OVER (ORDER BY weight DESC,series) AS pos FROM (SELECT *,sum(amount) OVER (PARTITION BY series) AS weight FROM (" + grouped + "))) WHERE pos <= ? ORDER BY pos,bucket"
	args = append(args, d.q.Limit+1)
	rows, err := d.conn.Query(d.ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	values := map[string]map[int64]float64{}
	for rows.Next() {
		var at time.Time
		var series string
		var value float64
		if err := rows.Scan(&at, &series, &value); err != nil {
			return err
		}
		if m.series == "" {
			series = metric
		}
		if _, ok := values[series]; !ok && len(values) >= d.q.Limit {
			d.Truncated = true
			continue
		}
		if values[series] == nil {
			values[series] = map[int64]float64{}
		}
		values[series][at.Unix()] = value
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(values) == 0 && m.series == "" {
		values[metric] = map[int64]float64{}
	}
	d.appendPoints(values, s.from, m.sampled)
	return nil
}

func (d *dashboard) hasFilters() bool {
	q := d.q
	return q.User != "" || q.Channel != "" || q.Client != "" || q.Namespace != "" || q.Op != "" || q.Code != nil || q.LabelKey != ""
}

func (d *dashboard) appendPoints(values map[string]map[int64]float64, from time.Time, sampled bool) {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	if !from.Before(d.q.To) {
		return
	}
	for at := from.Truncate(d.width()); at.Before(d.q.To); at = at.Add(d.width()) {
		for _, name := range names {
			value, ok := values[name][at.Unix()]
			if ok || !sampled {
				d.Points = append(d.Points, Point{at.UTC(), name, value})
			}
		}
	}
}

// A subscription sample is an observation, not a delivery receipt. Use only a
// recent preceding observation for the same channel, never a later sample.
func (d *dashboard) delivered() error {
	if d.q.User != "" || d.q.Client != "" || d.q.LabelKey != "" || d.q.Op != "" || d.q.Code != nil {
		return ErrInvalidQuery
	}
	if d.hidden("channel") || d.hidden("client") {
		return ErrExportDisabled
	}
	p, err := d.selection("publications")
	if err != nil {
		return err
	}
	sub, err := d.selectRange("subscriptions", d.q.From.Add(-20*time.Second))
	if err != nil {
		return err
	}
	// Samples from separate nodes need not land on the same second. For each
	// publication second use each node's most recent sample within two ticks.
	// Aggregate publications before joining and broadcast the right side for
	// distributed deployments (subscriptions are sharded by client).
	samples := "SELECT channel,node,time AS sample,uniqExact(client) AS members FROM " + d.table("subscriptions") +
		" WHERE " + sub.where + " AND channel != '' AND client != '' GROUP BY channel,node,sample"
	byNode := "SELECT channel,node,addSeconds(sample,age) AS observed_at,argMax(members,sample) AS last_members FROM (" +
		samples + ") ARRAY JOIN range(21) AS age GROUP BY channel,node,observed_at"
	audience := "SELECT channel,observed_at,sum(last_members) AS audience FROM (" + byNode + ") GROUP BY channel,observed_at"
	published := "SELECT channel,time,count() AS pubs FROM " + d.table("publications") + " WHERE " + p.where +
		" AND channel != '' GROUP BY channel,time"
	query := "SELECT " + d.bucket() + " AS bucket,toFloat64(sum(pubs * audience)),countIf(audience=0) FROM (" +
		published + ") AS p GLOBAL LEFT JOIN (" + audience + ") AS s ON p.channel=s.channel AND p.time=s.observed_at GROUP BY bucket ORDER BY bucket"
	rows, err := d.conn.Query(d.ctx, query, append(p.args, sub.args...)...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	values := map[int64]float64{}
	total, peak := 0.0, 0.0
	for rows.Next() {
		var at time.Time
		var v float64
		var missing uint64
		if err := rows.Scan(&at, &v, &missing); err != nil {
			return err
		}
		values[at.Unix()] = v
		total += v
		peak = max(peak, v)
		if missing > 0 {
			d.Partial = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	start := maxTime(p.from, sub.from)
	d.appendPoints(map[string]map[int64]float64{"delivered": values}, start, false)
	d.Summary["delivered"], d.Summary["peak_delivered_bucket"] = total, peak
	return nil
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
