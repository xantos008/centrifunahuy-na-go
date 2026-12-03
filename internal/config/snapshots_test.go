// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSnapshotConfig(t *testing.T) {
	c := DefaultConfig()
	opts := &c.ClickHouseAnalytics
	require.False(t, opts.Snapshots.Enabled)
	require.Equal(t, "14 DAY", opts.Snapshots.TTL)
	opts.Snapshots.Enabled = true
	require.ErrorContains(t, c.Validate(), "admin.enabled")
	c.Admin.Enabled = true
	c.Database.Enabled = true
	c.Database.PostgreSQL.DSN = "postgres://localhost:5432/test"
	require.ErrorContains(t, c.Validate(), "clickhouse_analytics.enabled")
	opts.Enabled = true
	opts.ClickHouseDatabase = "snapshots"
	opts.ClickHouseDSN = []string{"tcp://localhost:9000"}
	require.NoError(t, c.Validate())
	ttl, err := opts.Snapshots.Retention()
	require.NoError(t, err)
	require.Equal(t, 14*24*time.Hour, ttl)
	for _, bad := range []string{"http://user:fixture@localhost:8123", "tcp://localhost", "tcp://localhost:0", "tcp://localhost:9000/db/table", "tcp://localhost:9000?password=fixture"} {
		opts.ClickHouseDSN = []string{bad}
		err := c.Validate()
		require.Error(t, err)
		require.NotContains(t, err.Error(), "fixture")
	}
	opts.ClickHouseDatabase = ""
	opts.ClickHouseDSN = []string{"tcp://localhost:9000/snapshots"}
	require.NoError(t, c.Validate())
	for _, bad := range []string{"0 DAY", "-1 DAY", "10 YEARS", "2 DAY + 3 DAY", "99999999999 WEEK"} {
		opts.Snapshots.TTL = bad
		require.ErrorContains(t, c.Validate(), "snapshots.ttl")
	}
}
