// Package store is the Postgres-backed status store for DeployLite.
//
// It owns the apps, builds, deploys and build_logs tables, runs idempotent
// migrations on startup, and exposes the queries the rest of the system needs
// (history, the current live deploy, log lines, etc.).
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// Store wraps a pgx connection pool.
type Store struct {
	pool *pgxpool.Pool
}

// New opens a connection pool against databaseURL and verifies connectivity.
func New(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases the underlying pool.
func (s *Store) Close() { s.pool.Close() }

// Ping checks database connectivity (used by /readyz).
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Pool exposes the underlying pool (used by logbus for its own table).
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

const migrationSQL = `
CREATE TABLE IF NOT EXISTS apps (
	name           TEXT PRIMARY KEY,
	build_context  TEXT NOT NULL,
	container_port INTEGER NOT NULL,
	env            JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE TABLE IF NOT EXISTS builds (
	id          BIGSERIAL PRIMARY KEY,
	app         TEXT NOT NULL REFERENCES apps(name),
	commit      TEXT NOT NULL,
	image_tag   TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL,
	created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
	finished_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS builds_app_idx ON builds(app, id DESC);

CREATE TABLE IF NOT EXISTS deploys (
	id           BIGSERIAL PRIMARY KEY,
	app          TEXT NOT NULL REFERENCES apps(name),
	build_id     BIGINT NOT NULL REFERENCES builds(id),
	image_tag    TEXT NOT NULL,
	container_id TEXT NOT NULL DEFAULT '',
	host_port    INTEGER NOT NULL DEFAULT 0,
	version      TEXT NOT NULL,
	status       TEXT NOT NULL,
	created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS deploys_app_idx ON deploys(app, id DESC);

CREATE TABLE IF NOT EXISTS build_logs (
	id         BIGSERIAL PRIMARY KEY,
	build_id   BIGINT NOT NULL REFERENCES builds(id),
	line       TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS build_logs_build_idx ON build_logs(build_id, id);
`

// Migrate runs idempotent schema migrations.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, migrationSQL); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

// --- Apps ---

// UpsertApp inserts or updates an app definition.
func (s *Store) UpsertApp(ctx context.Context, a App) error {
	env, err := json.Marshal(a.Env)
	if err != nil {
		return fmt.Errorf("marshal env: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO apps (name, build_context, container_port, env)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (name) DO UPDATE SET
			build_context = EXCLUDED.build_context,
			container_port = EXCLUDED.container_port,
			env = EXCLUDED.env`,
		a.Name, a.BuildContext, a.ContainerPort, env)
	if err != nil {
		return fmt.Errorf("upsert app: %w", err)
	}
	return nil
}

// GetApp returns a single app by name.
func (s *Store) GetApp(ctx context.Context, name string) (App, error) {
	var a App
	var env []byte
	err := s.pool.QueryRow(ctx, `
		SELECT name, build_context, container_port, env FROM apps WHERE name = $1`, name).
		Scan(&a.Name, &a.BuildContext, &a.ContainerPort, &env)
	if errors.Is(err, pgx.ErrNoRows) {
		return App{}, ErrNotFound
	}
	if err != nil {
		return App{}, err
	}
	if len(env) > 0 {
		_ = json.Unmarshal(env, &a.Env)
	}
	if a.Env == nil {
		a.Env = map[string]string{}
	}
	return a, nil
}

// ListApps returns all registered apps ordered by name.
func (s *Store) ListApps(ctx context.Context) ([]App, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT name, build_context, container_port, env FROM apps ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		var a App
		var env []byte
		if err := rows.Scan(&a.Name, &a.BuildContext, &a.ContainerPort, &env); err != nil {
			return nil, err
		}
		if len(env) > 0 {
			_ = json.Unmarshal(env, &a.Env)
		}
		if a.Env == nil {
			a.Env = map[string]string{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- Builds ---

// CreateBuild inserts a new build row in the queued state and returns it.
func (s *Store) CreateBuild(ctx context.Context, app, commit string) (Build, error) {
	var b Build
	err := s.pool.QueryRow(ctx, `
		INSERT INTO builds (app, commit, status)
		VALUES ($1, $2, $3)
		RETURNING id, app, commit, image_tag, status, created_at, finished_at`,
		app, commit, StatusQueued).
		Scan(&b.ID, &b.App, &b.Commit, &b.ImageTag, &b.Status, &b.CreatedAt, &b.FinishedAt)
	if err != nil {
		return Build{}, fmt.Errorf("create build: %w", err)
	}
	return b, nil
}

// SetBuildStatus updates a build's status (and, when terminal, finished_at).
func (s *Store) SetBuildStatus(ctx context.Context, id int64, status string) error {
	var finished interface{}
	if status == StatusSuccess || status == StatusFailed {
		finished = time.Now()
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE builds SET status = $2, finished_at = COALESCE($3, finished_at)
		WHERE id = $1`, id, status, finished)
	return err
}

// SetBuildImage records the produced image tag for a build.
func (s *Store) SetBuildImage(ctx context.Context, id int64, imageTag string) error {
	_, err := s.pool.Exec(ctx, `UPDATE builds SET image_tag = $2 WHERE id = $1`, id, imageTag)
	return err
}

// GetBuild returns a single build by id.
func (s *Store) GetBuild(ctx context.Context, id int64) (Build, error) {
	var b Build
	err := s.pool.QueryRow(ctx, `
		SELECT id, app, commit, image_tag, status, created_at, finished_at
		FROM builds WHERE id = $1`, id).
		Scan(&b.ID, &b.App, &b.Commit, &b.ImageTag, &b.Status, &b.CreatedAt, &b.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Build{}, ErrNotFound
	}
	return b, err
}

// ListBuilds returns recent builds for an app, newest first.
func (s *Store) ListBuilds(ctx context.Context, app string, limit int) ([]Build, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, app, commit, image_tag, status, created_at, finished_at
		FROM builds WHERE app = $1 ORDER BY id DESC LIMIT $2`, app, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Build
	for rows.Next() {
		var b Build
		if err := rows.Scan(&b.ID, &b.App, &b.Commit, &b.ImageTag, &b.Status, &b.CreatedAt, &b.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// --- Deploys ---

// CreateDeploy inserts a new deploy row and returns it.
func (s *Store) CreateDeploy(ctx context.Context, d Deploy) (Deploy, error) {
	err := s.pool.QueryRow(ctx, `
		INSERT INTO deploys (app, build_id, image_tag, container_id, host_port, version, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, created_at`,
		d.App, d.BuildID, d.ImageTag, d.ContainerID, d.HostPort, d.Version, d.Status).
		Scan(&d.ID, &d.CreatedAt)
	if err != nil {
		return Deploy{}, fmt.Errorf("create deploy: %w", err)
	}
	return d, nil
}

// UpdateDeploy persists mutable deploy fields after the container is running.
func (s *Store) UpdateDeploy(ctx context.Context, d Deploy) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE deploys
		SET container_id = $2, host_port = $3, status = $4
		WHERE id = $1`, d.ID, d.ContainerID, d.HostPort, d.Status)
	return err
}

// SetDeployStatus updates a deploy's status.
func (s *Store) SetDeployStatus(ctx context.Context, id int64, status string) error {
	_, err := s.pool.Exec(ctx, `UPDATE deploys SET status = $2 WHERE id = $1`, id, status)
	return err
}

// GetDeploy returns a single deploy by id.
func (s *Store) GetDeploy(ctx context.Context, id int64) (Deploy, error) {
	var d Deploy
	err := s.pool.QueryRow(ctx, `
		SELECT id, app, build_id, image_tag, container_id, host_port, version, status, created_at
		FROM deploys WHERE id = $1`, id).
		Scan(&d.ID, &d.App, &d.BuildID, &d.ImageTag, &d.ContainerID, &d.HostPort, &d.Version, &d.Status, &d.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deploy{}, ErrNotFound
	}
	return d, err
}

// ListDeploys returns recent deploys for an app, newest first.
func (s *Store) ListDeploys(ctx context.Context, app string, limit int) ([]Deploy, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, app, build_id, image_tag, container_id, host_port, version, status, created_at
		FROM deploys WHERE app = $1 ORDER BY id DESC LIMIT $2`, app, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Deploy
	for rows.Next() {
		var d Deploy
		if err := rows.Scan(&d.ID, &d.App, &d.BuildID, &d.ImageTag, &d.ContainerID, &d.HostPort, &d.Version, &d.Status, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// CurrentLive returns the current live deploy for an app, if any.
func (s *Store) CurrentLive(ctx context.Context, app string) (Deploy, error) {
	var d Deploy
	err := s.pool.QueryRow(ctx, `
		SELECT id, app, build_id, image_tag, container_id, host_port, version, status, created_at
		FROM deploys WHERE app = $1 AND status = $2
		ORDER BY id DESC LIMIT 1`, app, StatusLive).
		Scan(&d.ID, &d.App, &d.BuildID, &d.ImageTag, &d.ContainerID, &d.HostPort, &d.Version, &d.Status, &d.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deploy{}, ErrNotFound
	}
	return d, err
}

// PromoteLive marks newID live and supersedes any other live deploy for the
// same app in a single transaction. It returns the previously-live deploy (if
// any) so the caller can stop that container.
func (s *Store) PromoteLive(ctx context.Context, app string, newID int64) (prev Deploy, hadPrev bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Deploy{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Find an existing live deploy for this app, other than newID.
	row := tx.QueryRow(ctx, `
		SELECT id, app, build_id, image_tag, container_id, host_port, version, status, created_at
		FROM deploys WHERE app = $1 AND status = $2 AND id <> $3
		ORDER BY id DESC LIMIT 1`, app, StatusLive, newID)
	err = row.Scan(&prev.ID, &prev.App, &prev.BuildID, &prev.ImageTag, &prev.ContainerID,
		&prev.HostPort, &prev.Version, &prev.Status, &prev.CreatedAt)
	switch {
	case err == nil:
		hadPrev = true
		if _, err = tx.Exec(ctx, `UPDATE deploys SET status = $2 WHERE id = $1`, prev.ID, StatusSuperseded); err != nil {
			return Deploy{}, false, err
		}
	case errors.Is(err, pgx.ErrNoRows):
		hadPrev = false
		err = nil
	default:
		return Deploy{}, false, err
	}

	if _, err = tx.Exec(ctx, `UPDATE deploys SET status = $2 WHERE id = $1`, newID, StatusLive); err != nil {
		return Deploy{}, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Deploy{}, false, err
	}
	return prev, hadPrev, nil
}

// LastSuccessfulDeployBefore returns the most recent live-or-superseded deploy
// for an app, excluding excludeID. It is used to pick a rollback target.
func (s *Store) LastSuccessfulDeployBefore(ctx context.Context, app string, excludeID int64) (Deploy, error) {
	var d Deploy
	err := s.pool.QueryRow(ctx, `
		SELECT id, app, build_id, image_tag, container_id, host_port, version, status, created_at
		FROM deploys
		WHERE app = $1 AND id <> $2 AND status IN ($3, $4)
		ORDER BY id DESC LIMIT 1`, app, excludeID, StatusLive, StatusSuperseded).
		Scan(&d.ID, &d.App, &d.BuildID, &d.ImageTag, &d.ContainerID, &d.HostPort, &d.Version, &d.Status, &d.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deploy{}, ErrNotFound
	}
	return d, err
}
