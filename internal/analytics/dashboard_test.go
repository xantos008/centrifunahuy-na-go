// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestDashboardQueryLimits(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	base := Query{From: now.Add(-time.Hour), To: now}
	for _, tc := range []struct {
		view   string
		change func(*Query)
	}{
		{"trends", func(q *Query) { q.From = q.To }},
		{"trends", func(q *Query) { q.From = q.To.Add(-31 * 24 * time.Hour) }},
		{"trends", func(q *Query) { q.To = q.To.Add(10 * time.Minute) }},
		{"trends", func(q *Query) { q.To = q.To.Add(time.Nanosecond) }},
		{"trends", func(q *Query) { q.Limit = 21 }},
		{"leaderboard", func(q *Query) { q.Order = "unrecognized" }},
		{"user", func(q *Query) { q.User = "alice"; q.Channel = "room" }},
		{"connection", func(q *Query) { q.User = "alice" }},
		{"recorder", func(q *Query) { q.Client = "a"; q.User = "alice" }},
		{"export", func(q *Query) { q.User = "alice"; q.Limit = 5001 }},
		{"channel", func(q *Query) { q.Channel = "room"; q.Noise = "important" }},
		{"trends", func(q *Query) { q.LabelKey = "authorization" }},
	} {
		q := base
		tc.change(&q)
		require.ErrorIs(t, validateQuery(tc.view, &q, now), ErrInvalidQuery)
	}
	q := base
	q.Client = "c"
	require.NoError(t, validateQuery("export", &q, now))
	require.Equal(t, 5000, q.Limit)
	s := &Store{reads: make(chan struct{}, 2)}
	s.reads <- struct{}{}
	s.reads <- struct{}{}
	_, err := s.Query(context.Background(), "export", q)
	require.ErrorIs(t, err, ErrQueryBusy)
}

func TestDashboardRetentionCutoff(t *testing.T) {
	at := time.Date(2024, time.March, 31, 12, 10, 9, 0, time.UTC)
	for ttl, want := range map[string]string{
		"1 MONTH":   "2024-02-29T12:10:09Z",
		"1 QUARTER": "2023-12-31T12:10:09Z",
		"1 YEAR":    "2023-03-31T12:10:09Z",
		"1 WEEK":    "2024-03-24T12:10:09Z",
	} {
		got := retentionCutoff(at, configtypes.AnalyticsExportOptions{TTL: ttl})
		require.Equal(t, want, got.Format(time.RFC3339))
	}
}
