// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package chstore provides native ClickHouse connectivity for analytics and snapshots.
package chstore

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"syscall"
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
	// The driver drains idle connections on Close, but a checked-out native
	// handshake can otherwise outlive the application's shutdown budget.
	lifetime, stop := context.WithCancel(context.Background())
	options.DialContext = poolDialer(lifetime, options)
	conn, err := clickhouse.Open(&options)
	if err != nil {
		stop()
		return nil, connectionError("open native ClickHouse connection pool", err)
	}
	return &nativePool{Conn: conn, stop: stop}, nil
}

type nativePool struct {
	driver.Conn
	stop context.CancelFunc
}

func (p *nativePool) Close() error {
	p.stop()
	return p.Conn.Close()
}

type poolSocket struct {
	net.Conn
	unregister func() bool
}

func (s *poolSocket) Close() error {
	s.unregister()
	return s.Conn.Close()
}

// SyscallConn preserves the native driver's liveness check on pooled TCP sockets.
func (s *poolSocket) SyscallConn() (syscall.RawConn, error) {
	raw, ok := underlyingSocket(s.Conn).(syscall.Conn)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	return raw.SyscallConn()
}

func underlyingSocket(conn net.Conn) net.Conn {
	if secured, ok := conn.(*tls.Conn); ok {
		return secured.NetConn()
	}
	return conn
}

func poolDialer(lifetime context.Context, options clickhouse.Options) func(context.Context, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: options.DialTimeout}
	dial := dialer.DialContext
	if options.TLS != nil {
		dial = (&tls.Dialer{NetDialer: dialer, Config: options.TLS}).DialContext
	}
	return func(ctx context.Context, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, options.DialTimeout)
		defer cancel()
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		conn, err := dial(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		unregister := context.AfterFunc(lifetime, func() { _ = underlyingSocket(conn).Close() })
		return &poolSocket{Conn: conn, unregister: unregister}, nil
	}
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
