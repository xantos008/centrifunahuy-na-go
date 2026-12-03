// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"time"
)

type ranking struct{ kind, field, measure, predicate string }

var rankings = map[string]ranking{
	"top_users_activity":       {"operations", "user", "count()", ""},
	"top_channels_activity":    {"operations", "channel", "count()", ""},
	"top_users_publications":   {"publications", "user", "count()", ""},
	"top_channels_subscribers": {"subscriptions", "channel", "uniqExact(client)", " AND client != ''"},
	"channel_subscribers":      {"subscriptions", "user", "uniqExact(client)", " AND client != ''"},
}

func (d *dashboard) leaderboard(metric, group string) error {
	r, ok := rankings[metric]
	if !ok || metric == "channel_subscribers" && group == "" || d.q.LabelKey != "" && d.q.LabelValue == "" {
		return ErrInvalidQuery
	}
	if d.hidden(r.field) || r.kind == "subscriptions" && d.hidden("client") {
		return ErrExportDisabled
	}
	s, err := d.selection(r.kind)
	if err != nil {
		return err
	}
	order := "total DESC,peak DESC"
	if d.q.Order == "peak" {
		order = "peak DESC,total DESC"
	}
	query := "SELECT entity,sum(n) AS total,max(n) AS peak,groupArray((bucket,n)) FROM " +
		"(SELECT " + r.field + " AS entity," + d.bucket() + " AS bucket,toFloat64(" + r.measure + ") AS n FROM " + d.table(r.kind) + " WHERE " + s.where + " AND " + r.field + " != ''" + r.predicate + " GROUP BY entity,bucket) " +
		"GROUP BY entity ORDER BY " + order + ",entity ASC LIMIT ?"
	limit := min(10, d.q.Limit)
	rows, err := d.conn.Query(d.ctx, query, append(s.args, limit+1)...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	start := d.q.From.Truncate(d.width())
	for rows.Next() {
		var row Rank
		var samples [][]any
		if err := rows.Scan(&row.Name, &row.Total, &row.Peak, &samples); err != nil {
			return err
		}
		if limit == 0 {
			d.Truncated = true
			continue
		}
		limit--
		row.Group = group
		row.Points = make([]float64, d.bucketCount())
		for _, tuple := range samples {
			if len(tuple) != 2 {
				return errDashboardRead
			}
			at, ok := tuple[0].(time.Time)
			n, okN := tuple[1].(float64)
			if !ok || !okN {
				return errDashboardRead
			}
			i := int(at.Sub(start) / d.width())
			if i >= 0 && i < len(row.Points) {
				row.Points[i] = n
			}
		}
		d.Ranks = append(d.Ranks, row)
	}
	return rows.Err()
}

func (d *dashboard) explorer(view string) error {
	s, err := d.selection("operations")
	if err != nil {
		return err
	}
	query := "SELECT count(),countIf(error != 0),countIf(op='disconnect'),uniqExactIf(client,client != ''),argMax(namespace,(time,namespace)) FROM " + d.table("operations") + " WHERE " + s.where
	var n, e, cl, c uint64
	var ns string
	if err := d.conn.QueryRow(d.ctx, query, s.args...).Scan(&n, &e, &cl, &c, &ns); err != nil {
		return err
	}
	d.Summary["operations"] = float64(n)
	if !d.hidden("error") {
		d.Summary["errors"] = float64(e)
	}
	if !d.hidden("op") {
		d.Summary["disconnects"] = float64(cl)
	}
	if !d.hidden("client") {
		d.Summary["connections"] = float64(c)
	}
	if view == "channel" && !d.hidden("namespace") {
		d.Namespace = ns
	}
	if err := d.explorerPoints(s); err != nil {
		return err
	}
	if err := d.events(view); err != nil {
		return err
	}
	if view == "user" || view == "connection" {
		if !d.enabled("connections") || d.hidden("client") {
			d.Partial = true
			return nil
		}
		return d.profiles()
	}
	if d.enabled("publications") {
		pub, err := d.selection("publications")
		if err != nil {
			return err
		}
		var count uint64
		if err = d.conn.QueryRow(d.ctx, "SELECT count() FROM "+d.table("publications")+" WHERE "+pub.where, pub.args...).Scan(&count); err != nil {
			return err
		}
		d.Summary["publications"] = float64(count)
		if !d.hidden("user") {
			if err = d.leaderboard("top_users_publications", "publishers"); err != nil {
				return err
			}
		}
	} else {
		d.Partial = true
	}
	if d.enabled("subscriptions") && !d.hidden("client") {
		if !d.hidden("user") {
			if err = d.leaderboard("channel_subscribers", "subscribers"); err != nil {
				return err
			}
		}
		if d.enabled("publications") {
			return d.delivered()
		}
	} else {
		d.Partial = true
	}
	return nil
}

func (d *dashboard) explorerPoints(s selection) error {
	query := "SELECT " + d.bucket() + " AS bucket,toFloat64(count()),toFloat64(countIf(error != 0)) FROM " +
		d.table("operations") + " WHERE " + s.where + " GROUP BY bucket"
	rows, err := d.conn.Query(d.ctx, query, s.args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	values := map[string]map[int64]float64{"operations": {}}
	showErrors := !d.hidden("error")
	if showErrors {
		values["errors"] = map[int64]float64{}
	}
	for rows.Next() {
		var at time.Time
		var all, failed float64
		if err := rows.Scan(&at, &all, &failed); err != nil {
			return err
		}
		values["operations"][at.Unix()] = all
		if showErrors {
			values["errors"][at.Unix()] = failed
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	d.appendPoints(values, s.from, false)
	return nil
}

func (d *dashboard) timeline(view string) error {
	if err := d.events(view); err != nil {
		return err
	}
	if view == "export" {
		return nil
	}
	if !d.enabled("connections") || d.hidden("client") {
		d.Partial = true
		return nil
	}
	return d.profiles()
}

func (d *dashboard) events(mode string) error {
	s, err := d.selection("operations")
	if err != nil {
		return err
	}
	order := " ASC"
	where := s.where
	errCond := "0"
	discCond := "0"
	lifeCond := "0"
	if !d.hidden("error") {
		errCond = "error != 0"
	}
	if !d.hidden("disconnect") {
		discCond = "disconnect != 0"
	}
	if !d.hidden("op") {
		lifeCond = "op IN ('connect','connecting','disconnect')"
	}
	switch {
	case mode == "user" || mode == "channel" || mode == "connection":
		where += " AND (" + errCond + " OR " + discCond + ")"
		order = " DESC"
	case d.q.Noise == "errors":
		where += " AND (" + errCond + " OR " + discCond + ")"
	case d.q.Noise == "lifecycle":
		where += " AND " + lifeCond
	case d.q.Noise == "important":
		where += " AND (" + errCond + " OR " + discCond + " OR " + lifeCond + ")"
	}
	// The tuple contains every output column. Rows still tied after sorting
	// are identical in both JSON and CSV.
	query := "SELECT time,client,user,channel,op,method,namespace,node,error,disconnect,duration FROM " + d.table("operations") + " WHERE " + where +
		" ORDER BY (time,client,user,op,channel,method,namespace,node,error,disconnect,duration)" + order + " LIMIT ?"
	rows, err := d.conn.Query(d.ctx, query, append(s.args, d.q.Limit+1)...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Time, &e.Client, &e.User, &e.Channel, &e.Op, &e.Method, &e.Namespace, &e.Node, &e.Error, &e.Disconnect, &e.Duration); err != nil {
			return err
		}
		if len(d.Events) >= d.q.Limit {
			d.Truncated = true
			continue
		}
		e.Time = e.Time.UTC()
		e.Client = d.privacy.text("client", e.Client)
		e.User = d.privacy.text("user", e.User)
		e.Channel = d.privacy.text("channel", e.Channel)
		e.Op = d.privacy.text("op", e.Op)
		e.Method = d.privacy.text("method", e.Method)
		e.Namespace = d.privacy.text("namespace", e.Namespace)
		e.Node = d.privacy.text("node", e.Node)
		if d.hidden("error") {
			e.Error = 0
		}
		if d.hidden("disconnect") {
			e.Disconnect = 0
		}
		if d.hidden("duration") {
			e.Duration = 0
		}
		d.Events = append(d.Events, e)
	}
	return rows.Err()
}

func (d *dashboard) profiles() error {
	s, err := d.selection("connections")
	if err != nil {
		return err
	}
	// Select one coherent latest sample for identity, with deterministic ties.
	// RTT uses all nonzero samples for this client across the requested interval.
	tuple := "(user,name,version,transport,node,connected_at,labels)"
	query := "SELECT client,p.1,p.2,p.3,p.4,p.5,p.6,p.7,rtt FROM (SELECT client,argMax(" + tuple + ",(time,user,name,version,transport,node,connected_at,toJSONString(labels))) AS p," +
		"if(countIf(latency>0)=0,0,toFloat64(quantileExactIf(0.95)(latency,latency>0))) AS rtt FROM " + d.table("connections") + " WHERE " + s.where + " AND client!='' GROUP BY client) ORDER BY client LIMIT ?"
	limit := min(100, d.q.Limit)
	rows, err := d.conn.Query(d.ctx, query, append(s.args, limit+1)...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var p Profile
		if err := rows.Scan(&p.Client, &p.User, &p.Name, &p.Version, &p.Transport, &p.Node, &p.ConnectedAt, &p.Labels, &p.LatencyP95); err != nil {
			_ = rows.Close()
			return err
		}
		if len(d.Profiles) >= limit {
			d.Truncated = true
			continue
		}
		p.User = d.privacy.text("user", p.User)
		p.Client = d.privacy.text("client", p.Client)
		p.Name = d.privacy.text("name", p.Name)
		p.Version = d.privacy.text("version", p.Version)
		p.Transport = d.privacy.text("transport", p.Transport)
		p.Node = d.privacy.text("node", p.Node)
		p.Labels = d.privacy.labels(p.Labels)
		if d.hidden("latency") {
			p.LatencyP95 = 0
		}
		if d.hidden("connected_at") {
			p.ConnectedAt = time.Time{}
		} else {
			p.ConnectedAt = p.ConnectedAt.UTC()
			p.Tail = p.ConnectedAt.Unix() > 0 && p.ConnectedAt.Before(d.q.From)
		}
		d.Profiles = append(d.Profiles, p)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	if !d.hidden("latency") {
		var value float64
		err = d.conn.QueryRow(d.ctx, "SELECT if(countIf(latency>0)=0,0,toFloat64(quantileExactIf(0.95)(latency,latency>0))) FROM "+d.table("connections")+" WHERE "+s.where, s.args...).Scan(&value)
		if err != nil {
			return err
		}
		d.Summary["latency_p95"] = value
	}
	return nil
}
