// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package chstore provides native ClickHouse connectivity for analytics and snapshots.
package chstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const (
	connectionTimeout  = 5 * time.Second
	startupPingTimeout = 30 * time.Second
)

// Open builds the native connection pool. When startup ping is enabled, every
// configured endpoint must respond individually before the pool is returned.
func Open(ctx context.Context, cfg configtypes.ClickHouseAnalytics) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	options, err := nativeOptions(cfg)
	if err != nil {
		return nil, err
	}
	if !cfg.SkipPingOnStart {
		pingCtx, cancel := context.WithTimeout(ctx, startupPingTimeout)
		defer cancel()
		for i, address := range options.Addr {
			only := options
			only.Addr = []string{address}
			if err := ping(pingCtx, only); err != nil {
				action := fmt.Sprintf("ping native ClickHouse address %d", i+1)
				return nil, connectionError(action, err)
			}
		}
	}
	conn, err := clickhouse.Open(&options)
	if err != nil {
		return nil, connectionError("open native ClickHouse connection pool", err)
	}
	return conn, nil
}

func nativeOptions(cfg configtypes.ClickHouseAnalytics) (clickhouse.Options, error) {
	native, err := cfg.NativeConnection()
	if err != nil {
		return clickhouse.Options{}, err
	}
	tlsConfig, err := cfg.TLS.ToGoTLSConfig("ClickHouse")
	if err != nil {
		return clickhouse.Options{}, connectionError("initialize native ClickHouse TLS", err)
	}
	return clickhouse.Options{
		Protocol: clickhouse.Native,
		TLS:      tlsConfig,
		Auth: clickhouse.Auth{
			Database: native.Database,
			Username: native.Username,
			Password: native.Password,
		},
		Addr:                 native.Addresses,
		DialTimeout:          connectionTimeout,
		ReadTimeout:          connectionTimeout,
		MaxOpenConns:         4,
		MaxIdleConns:         2,
		ConnOpenStrategy:     clickhouse.ConnOpenInOrder,
		FreeBufOnConnRelease: true,
	}, nil
}

func ping(ctx context.Context, options clickhouse.Options) error {
	conn, err := clickhouse.Open(&options)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(ctx, connectionTimeout)
	defer cancel()
	if err := conn.Ping(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}

// Driver and TLS errors may include credentials, addresses, or local file paths.
func connectionError(action string, err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s: %w", action, context.DeadlineExceeded)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %w", action, context.Canceled)
	}
	var exception *clickhouse.Exception
	if errors.As(err, &exception) {
		return fmt.Errorf("%s (ClickHouse code %d)", action, exception.Code)
	}
	return errors.New(action)
}
