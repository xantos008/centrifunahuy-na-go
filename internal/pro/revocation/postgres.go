// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package revocation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/xantos008/centrifunahuy-na-go/internal/pgschema"
)

const postgresTimeout = 5 * time.Second

const postgresSchema = `
CREATE TABLE IF NOT EXISTS cedrazeka_access_rules (
	scope TEXT NOT NULL DEFAULT 'default',
	kind TEXT NOT NULL,
	subject BYTEA NOT NULL,
	channel BYTEA NOT NULL,
	issued_before BIGINT NOT NULL,
	expires BIGINT NOT NULL,
	PRIMARY KEY (scope, kind, subject, channel)
);
CREATE INDEX IF NOT EXISTS cedrazeka_access_rules_expiry
	ON cedrazeka_access_rules (scope, kind, expires) WHERE expires <> 0;
`

var errStoreKind = errors.New("access rule kind does not match storage")

type postgresStore struct {
	pool     *pgxpool.Pool
	kind     Kind
	ownsPool bool
}

func NewPostgres(ctx context.Context, dsn string, kind Kind) (Store, error) {
	if dsn == "" {
		return nil, errors.New("PostgreSQL access rule storage requires a DSN")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL access rule storage DSN")
	}
	ctx, cancel := context.WithTimeout(ctx, postgresTimeout)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, storeError("initialize PostgreSQL access rule storage", err)
	}
	if err := InitPostgresSchema(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &postgresStore{pool: pool, kind: kind, ownsPool: true}, nil
}

// InitPostgresSchema prepares the revocation table on the primary.
func InitPostgresSchema(ctx context.Context, pool *pgxpool.Pool) error {
	ctx, cancel := context.WithTimeout(ctx, postgresTimeout)
	defer cancel()
	if err := pgschema.RetrySchemaExec(ctx, func(ctx context.Context) error {
		_, err := pool.Exec(ctx, postgresSchema)
		return err
	}); err != nil {
		return storeError("initialize PostgreSQL access rule schema", err)
	}
	return nil
}

// UsePostgres uses a primary pool prepared by InitPostgresSchema and managed by the caller.
func UsePostgres(pool *pgxpool.Pool, kind Kind) Store {
	return &postgresStore{pool: pool, kind: kind}
}

// Each kind locks independently. A read-committed transaction takes fresh
// snapshots after acquiring the lock, so concurrent writers cannot exceed
// capacity and a load cannot observe a partly applied write.
func (s *postgresStore) withRules(ctx context.Context, fn func(context.Context, pgx.Tx, int64) error) error {
	ctx, cancel := context.WithTimeout(ctx, postgresTimeout)
	defer cancel()
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
SELECT pg_advisory_xact_lock(hashtext('cedrazeka_access_rules/default'), hashtext($1))
`, string(s.kind))
		if err != nil {
			return err
		}
		var now int64
		if err := tx.QueryRow(ctx, "SELECT floor(extract(epoch FROM clock_timestamp()))::bigint").Scan(&now); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
DELETE FROM cedrazeka_access_rules WHERE scope = 'default' AND kind = $1 AND expires <> 0 AND expires <= $2
`, string(s.kind), now)
		if err != nil {
			return err
		}
		return fn(ctx, tx, now)
	})
}

func (s *postgresStore) Write(ctx context.Context, rule Rule, remove bool) error {
	if rule.Kind != s.kind {
		return errStoreKind
	}
	kind := string(s.kind)
	subject, channel := []byte(rule.Subject), []byte(rule.Channel)
	err := s.withRules(ctx, func(ctx context.Context, tx pgx.Tx, now int64) error {
		if remove {
			_, err := tx.Exec(ctx, `
DELETE FROM cedrazeka_access_rules WHERE scope = 'default' AND kind = $1 AND subject = $2 AND channel = $3
`, kind, subject, channel)
			return err
		}
		if rule.Expires != 0 && rule.Expires <= now {
			return nil
		}
		tag, err := tx.Exec(ctx, `
WITH existing AS (
	SELECT 1 FROM cedrazeka_access_rules WHERE scope = 'default' AND kind = $1 AND subject = $2 AND channel = $3
)
INSERT INTO cedrazeka_access_rules (kind, subject, channel, issued_before, expires)
SELECT $1, $2, $3, $4, $5
WHERE EXISTS (SELECT 1 FROM existing)
	OR (SELECT count(*) FROM cedrazeka_access_rules WHERE scope = 'default' AND kind = $1) < $6
ON CONFLICT (scope, kind, subject, channel) DO UPDATE SET
	issued_before = CASE WHEN $1 = 'invalidate' AND cedrazeka_access_rules.issued_before > EXCLUDED.issued_before
		THEN cedrazeka_access_rules.issued_before ELSE EXCLUDED.issued_before END,
	expires = CASE WHEN $1 = 'invalidate' AND cedrazeka_access_rules.issued_before > EXCLUDED.issued_before
		THEN cedrazeka_access_rules.expires ELSE EXCLUDED.expires END
`, kind, subject, channel, rule.Before, rule.Expires, maxEntries)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrCapacity
		}
		return err
	})
	if err != nil {
		return storeError("write PostgreSQL access rule", err)
	}
	return nil
}

func (s *postgresStore) Load(ctx context.Context, kind Kind) (map[Key]Rule, error) {
	if kind != s.kind {
		return nil, errStoreKind
	}
	out := make(map[Key]Rule)
	err := s.withRules(ctx, func(ctx context.Context, tx pgx.Tx, _ int64) error {
		rows, err := tx.Query(ctx, `
SELECT subject, channel, issued_before, expires FROM cedrazeka_access_rules
WHERE scope = 'default' AND kind = $1 LIMIT $2
`, string(kind), maxEntries+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if len(out) >= maxEntries {
				return ErrCapacity
			}
			var subject, channel []byte
			rule := Rule{Kind: kind}
			if err := rows.Scan(&subject, &channel, &rule.Before, &rule.Expires); err != nil {
				return err
			}
			rule.Subject, rule.Channel = string(subject), string(channel)
			out[Key{Subject: rule.Subject, Channel: rule.Channel}] = rule
		}
		return rows.Err()
	})
	if err != nil {
		return nil, storeError("load PostgreSQL access rules", err)
	}
	return out, nil
}

func (s *postgresStore) Close() {
	if s.ownsPool {
		s.pool.Close()
	}
}

// Storage errors can contain identifiers or a connection string. Preserve
// stable categories and PostgreSQL's error code without including that text.
func storeError(action string, err error) error {
	switch {
	case errors.Is(err, ErrCapacity):
		return ErrCapacity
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
