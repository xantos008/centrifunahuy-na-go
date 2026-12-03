// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClickHouseNativeConnectionDatabase(t *testing.T) {
	cfg := ClickHouseAnalytics{
		ClickHouseCluster: "test_cluster",
		ClickHouseDSN: []string{
			"tcp://user:fixture%40password@[::1]:9000/test_db",
			"tcp://user:fixture%40password@localhost:9001",
		},
	}
	native, err := cfg.NativeConnection()
	require.NoError(t, err)
	require.Equal(t, "test_db", native.Database)
	require.Equal(t, []string{"[::1]:9000", "localhost:9001"}, native.Addresses)
	require.Equal(t, "user", native.Username)
	require.Equal(t, "fixture@password", native.Password)

	cfg.ClickHouseDSN[1] += "/second_db"
	require.ErrorContains(t, cfg.ValidateConnectivity(), "same database")
	cfg.ClickHouseDatabase = "explicit_db"
	database, err := cfg.DatabaseName()
	require.NoError(t, err)
	require.Equal(t, "explicit_db", database)
}

func TestClickHouseNativeConnectionRejectsInvalidConfiguration(t *testing.T) {
	const goodDSN = "tcp://user:fixture@localhost:9000/db"
	for _, tc := range []struct {
		name     string
		database string
		cluster  string
		dsn      []string
		wantErr  string
	}{
		{name: "missing addresses", wantErr: "1 to 64"},
		{name: "standalone failover", dsn: []string{goodDSN, goodDSN}, wantErr: "exactly one address"},
		{name: "missing database", dsn: []string{"tcp://localhost:9000"}, wantErr: "requires clickhouse_database"},
		{name: "unsafe explicit database", database: "fixture-db", dsn: []string{goodDSN}, wantErr: "database identifier"},
		{name: "unsafe cluster", cluster: "fixture'cluster", dsn: []string{goodDSN}, wantErr: "cluster identifier"},
		{name: "non-native scheme", dsn: []string{"http://user:fixture@localhost:8123/db"}, wantErr: "invalid native ClickHouse address"},
		{name: "malformed escape", dsn: []string{"tcp://user:fixture%gg@localhost:9000/db"}, wantErr: "invalid native ClickHouse address"},
		{name: "missing port", dsn: []string{"tcp://user:fixture@localhost/db"}, wantErr: "invalid native ClickHouse port"},
		{name: "zero port", dsn: []string{"tcp://user:fixture@localhost:0/db"}, wantErr: "invalid native ClickHouse port"},
		{name: "out of range port", dsn: []string{"tcp://user:fixture@localhost:65536/db"}, wantErr: "invalid native ClickHouse port"},
		{name: "query not supported", dsn: []string{goodDSN + "?fixture"}, wantErr: "invalid native ClickHouse address"},
		{name: "fragment not supported", dsn: []string{goodDSN + "#"}, wantErr: "invalid native ClickHouse address"},
		{name: "nested path", dsn: []string{goodDSN + "/next"}, wantErr: "database identifier"},
		{name: "encoded unsafe database", dsn: []string{"tcp://localhost:9000/fixture%60"}, wantErr: "database identifier"},
		{name: "different credentials", cluster: "test_cluster", dsn: []string{goodDSN, "tcp://user:other@localhost:9001/db"}, wantErr: "same credentials"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ClickHouseAnalytics{
				ClickHouseDatabase: tc.database,
				ClickHouseCluster:  tc.cluster,
				ClickHouseDSN:      tc.dsn,
			}
			err := cfg.ValidateConnectivity()
			require.ErrorContains(t, err, tc.wantErr)
			require.NotContains(t, err.Error(), "fixture")
		})
	}
}

func FuzzClickHouseNativeConnection(f *testing.F) {
	for _, seed := range []string{"localhost:9000/db", "[::1]:9440/db", "localhost:9000/%2F", "%GG", "localhost:0/db", ""} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, address string) {
		const userInfo = "ch_secret_user:ch_secret_password"
		cfg := ClickHouseAnalytics{ClickHouseDSN: []string{"tcp://" + userInfo + "@" + address}}
		native, err := cfg.NativeConnection()
		if err != nil {
			require.NotContains(t, err.Error(), "ch_secret")
			return
		}
		require.NotEmpty(t, native.Database)
		require.False(t, strings.ContainsAny(native.Database, "`'\"/\\"))
	})
}
