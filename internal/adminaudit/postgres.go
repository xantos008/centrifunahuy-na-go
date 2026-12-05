// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package adminaudit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	postgresTimeout = 5 * time.Second
	maxConnections  = 4
)

// Postgres stores events in a separately provisioned PostgreSQL schema.
type Postgres struct {
	pool     *pgxpool.Pool
	ownsPool bool
}

var _ Store = (*Postgres)(nil)

// NewPostgres parses the DSN and builds a pool. Connections are opened on demand
// so the process can start during a database outage.
func NewPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("PostgreSQL audit storage requires a DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL audit storage DSN")
	}
	cfg.MaxConns = min(cfg.MaxConns, maxConnections)
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	if cfg.ConnConfig.ConnectTimeout <= 0 || cfg.ConnConfig.ConnectTimeout > postgresTimeout {
		cfg.ConnConfig.ConnectTimeout = postgresTimeout
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, postgresError("initialize PostgreSQL audit storage", err)
	}
	return &Postgres{pool: pool, ownsPool: true}, nil
}

// UsePostgres uses a primary pool managed by the caller.
func UsePostgres(pool *pgxpool.Pool) *Postgres {
	return &Postgres{pool: pool}
}

func (s *Postgres) Append(ctx context.Context, event Event) error {
	ctx, cancel := context.WithTimeout(ctx, postgresTimeout)
	defer cancel()
	_, err := s.pool.Exec(ctx, `
SELECT cedrazeka_audit.append_event($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
`, event.Time, event.RequestID, event.Action, event.Actor, event.Auth, event.Role, event.IP,
		event.Channel, event.User, event.Client, event.Channels, event.Users, event.TargetCount, event.AllUsers, event.Result)
	if err != nil {
		return postgresError("append PostgreSQL audit event", err)
	}
	return nil
}

func (s *Postgres) LastID(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, postgresTimeout)
	defer cancel()
	var id int64
	err := s.pool.QueryRow(ctx, `
SELECT COALESCE(MAX(id), 0) FROM cedrazeka_audit.events WHERE scope = 'default'
`).Scan(&id)
	if err != nil {
		return 0, postgresError("read PostgreSQL audit cursor", err)
	}
	return id, nil
}

func (s *Postgres) List(ctx context.Context, filter Filter) ([]Row, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)

	const base = `
SELECT id, event_time, request_id, action, actor, auth, role, ip, channel, user_id, client,
       channels, users, target_count, all_users, result
FROM cedrazeka_audit.events
WHERE scope = 'default' AND id > $1 AND id <= $2`
	const page = " ORDER BY id LIMIT $3"

	ctx, cancel := context.WithTimeout(ctx, postgresTimeout)
	defer cancel()
	var queryErr error
	var rows pgx.Rows
	switch {
	case filter.Actor != "" && filter.Action != "":
		rows, queryErr = s.pool.Query(ctx, base+" AND actor = $4 AND action = $5"+page, filter.After, filter.Through, limit, filter.Actor, filter.Action)
	case filter.Actor != "":
		rows, queryErr = s.pool.Query(ctx, base+" AND actor = $4"+page, filter.After, filter.Through, limit, filter.Actor)
	case filter.Action != "":
		rows, queryErr = s.pool.Query(ctx, base+" AND action = $4"+page, filter.After, filter.Through, limit, filter.Action)
	default:
		rows, queryErr = s.pool.Query(ctx, base+page, filter.After, filter.Through, limit)
	}
	if queryErr != nil {
		return nil, postgresError("list PostgreSQL audit events", queryErr)
	}
	defer rows.Close()
	result := make([]Row, 0, limit)
	for rows.Next() {
		var row Row
		if err := rows.Scan(&row.ID, &row.Time, &row.RequestID, &row.Action, &row.Actor,
			&row.Auth, &row.Role, &row.IP, &row.Channel, &row.User, &row.Client,
			&row.Channels, &row.Users, &row.TargetCount, &row.AllUsers, &row.Result); err != nil {
			return nil, postgresError("read PostgreSQL audit event", err)
		}
		row.Time = row.Time.UTC()
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("list PostgreSQL audit events", err)
	}
	return result, nil
}

func (s *Postgres) Close() {
	if s.ownsPool {
		s.pool.Close()
	}
}

// Connection and query errors can include the DSN or an audit field value.
func postgresError(action string, err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s: %w", action, context.DeadlineExceeded)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %w", action, context.Canceled)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%s (SQLSTATE %s)", action, pgErr.Code)
	}
	return errors.New(action)
}
