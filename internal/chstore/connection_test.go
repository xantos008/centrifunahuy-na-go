// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package chstore

import (
	"context"
	"crypto/tls"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestNativeOptions(t *testing.T) {
	cfg := configtypes.ClickHouseAnalytics{
		ClickHouseDSN: []string{"tcp://user:fixture@localhost:9440/realtime"},
		TLS: configtypes.TLSConfig{
			Enabled:    true,
			ServerName: "clickhouse.example",
		},
	}
	options, err := nativeOptions(cfg)
	require.NoError(t, err)
	require.Equal(t, clickhouse.Native, options.Protocol)
	require.Equal(t, []string{"localhost:9440"}, options.Addr)
	require.Equal(t, "realtime", options.Auth.Database)
	require.Equal(t, "user", options.Auth.Username)
	require.Equal(t, "fixture", options.Auth.Password)
	require.NotNil(t, options.TLS)
	require.Equal(t, uint16(tls.VersionTLS12), options.TLS.MinVersion)
	require.Equal(t, "clickhouse.example", options.TLS.ServerName)
	require.False(t, options.TLS.InsecureSkipVerify)
	require.Equal(t, 5*time.Second, options.DialTimeout)
	require.Equal(t, 5*time.Second, options.ReadTimeout)
}

func TestOpenSkipStartupPing(t *testing.T) {
	cfg := configtypes.ClickHouseAnalytics{
		ClickHouseDSN:   []string{"tcp://localhost:1/realtime"},
		SkipPingOnStart: true,
	}
	conn, err := Open(t.Context(), cfg)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = Open(ctx, cfg)
	require.ErrorIs(t, err, context.Canceled)
}

func TestNativeConnectionErrorsAreRedacted(t *testing.T) {
	const fixture = "fixture-secret"
	caPath := filepath.Join(t.TempDir(), fixture)
	require.NoError(t, os.WriteFile(caPath, []byte(fixture), 0600))
	cfg := configtypes.ClickHouseAnalytics{
		ClickHouseDSN: []string{"tcp://user:fixture-secret@localhost:9440/realtime"},
		TLS: configtypes.TLSConfig{
			Enabled:     true,
			ServerCAPem: configtypes.PEMData(caPath),
		},
	}
	_, err := Open(t.Context(), cfg)
	require.ErrorContains(t, err, "initialize native ClickHouse TLS")
	require.NotContains(t, err.Error(), fixture)

	err = connectionError("ping ClickHouse", &clickhouse.Exception{Code: 516, Message: fixture})
	require.ErrorContains(t, err, "ClickHouse code 516")
	require.NotContains(t, err.Error(), fixture)
	err = connectionError("ping ClickHouse", errors.New(fixture))
	require.EqualError(t, err, "ping ClickHouse")
}
