// Package store wraps Postgres access (via pgxpool) for LinkForge. It owns the
// schema migration and all SQL the api and worker need.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a code lookup misses.
var ErrNotFound = errors.New("link not found")

// Store is a thin wrapper around a pgx connection pool.
type Store struct {
	pool *pgxpool.Pool
}

// Link is a stored short link with its current click count.
type Link struct {
	Code      string    `json:"code"`
	URL       string    `json:"url"`
	Clicks    int64     `json:"clicks"`
	CreatedAt time.Time `json:"created_at"`
}

// Connect opens a pgx pool to the given DATABASE_URL, retrying with a simple
// backoff so the process tolerates Postgres starting after it. It returns once
// a ping succeeds or ctx is cancelled.
func Connect(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = 10
	cfg.MinConns = 1

	var pool *pgxpool.Pool
	backoff := 500 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		pool, err = pgxpool.NewWithConfig(ctx, cfg)
		if err == nil {
			pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err = pool.Ping(pingCtx)
			cancel()
			if err == nil {
				return &Store{pool: pool}, nil
			}
			pool.Close()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

// Close releases the underlying pool.
func (s *Store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

// Ping verifies the database is reachable (used by readiness checks).
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// Migrate creates the links table if it does not already exist. It is
// idempotent and safe to run on every startup.
func (s *Store) Migrate(ctx context.Context) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS links (
    id         BIGSERIAL PRIMARY KEY,
    code       TEXT UNIQUE NOT NULL,
    url        TEXT NOT NULL,
    clicks     BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ DEFAULT now()
);`
	_, err := s.pool.Exec(ctx, ddl)
	return err
}

// CreateLink inserts a new (code, url) row. It returns a unique-violation error
// (checkable with IsUniqueViolation) if the code already exists so callers can
// retry with a fresh code.
func (s *Store) CreateLink(ctx context.Context, code, url string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO links (code, url) VALUES ($1, $2)`, code, url)
	return err
}

// GetURL returns the destination URL for a code, or ErrNotFound.
func (s *Store) GetURL(ctx context.Context, code string) (string, error) {
	var url string
	err := s.pool.QueryRow(ctx, `SELECT url FROM links WHERE code = $1`, code).Scan(&url)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return url, err
}

// ListRecent returns up to limit links ordered by most recently created.
func (s *Store) ListRecent(ctx context.Context, limit int) ([]Link, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT code, url, clicks, created_at FROM links ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	links := make([]Link, 0, limit)
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.Code, &l.URL, &l.Clicks, &l.CreatedAt); err != nil {
			return nil, err
		}
		links = append(links, l)
	}
	return links, rows.Err()
}

// AddClicks atomically increments the stored click count for a code by n. It
// returns the number of rows affected (0 if the code is unknown).
func (s *Store) AddClicks(ctx context.Context, code string, n int64) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE links SET clicks = clicks + $1 WHERE code = $2`, n, code)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// IsUniqueViolation reports whether err is a Postgres unique_violation (23505).
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return false
}
