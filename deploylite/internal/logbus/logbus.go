// Package logbus is an in-memory pub/sub for build/deploy log lines keyed by
// build id. Lines are persisted to the build_logs table and fanned out to live
// subscribers (used by the SSE endpoint). Subscribers that fall behind are
// dropped from the live stream rather than blocking publishers.
package logbus

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Bus is the shared log bus.
type Bus struct {
	pool *pgxpool.Pool

	mu   sync.Mutex
	subs map[int64]map[*subscriber]struct{}
}

type subscriber struct {
	ch chan string
}

// New creates a Bus that persists lines using pool. pool may be nil in tests,
// in which case lines are only fanned out, not persisted.
func New(pool *pgxpool.Pool) *Bus {
	return &Bus{
		pool: pool,
		subs: make(map[int64]map[*subscriber]struct{}),
	}
}

// AppendLine persists a log line for buildID and fans it out to subscribers.
// Persistence errors are intentionally swallowed: log capture must never break
// a build/deploy.
func (b *Bus) AppendLine(ctx context.Context, buildID int64, line string) {
	if b.pool != nil {
		_, _ = b.pool.Exec(ctx,
			`INSERT INTO build_logs (build_id, line) VALUES ($1, $2)`, buildID, line)
	}
	b.fanout(buildID, line)
}

func (b *Bus) fanout(buildID int64, line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.subs[buildID] {
		select {
		case s.ch <- line:
		default:
			// Subscriber is slow; drop the line for this subscriber to avoid
			// blocking the publisher. The replay-on-connect path bounds loss.
		}
	}
}

// Subscribe registers a live subscriber for buildID. The returned channel
// receives subsequent lines. Callers must invoke the returned cancel func when
// done (e.g. when the SSE connection closes).
func (b *Bus) Subscribe(buildID int64) (<-chan string, func()) {
	s := &subscriber{ch: make(chan string, 256)}
	b.mu.Lock()
	if b.subs[buildID] == nil {
		b.subs[buildID] = make(map[*subscriber]struct{})
	}
	b.subs[buildID][s] = struct{}{}
	b.mu.Unlock()

	cancel := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if set, ok := b.subs[buildID]; ok {
			if _, present := set[s]; present {
				delete(set, s)
				close(s.ch)
			}
			if len(set) == 0 {
				delete(b.subs, buildID)
			}
		}
	}
	return s.ch, cancel
}

// Replay returns all persisted lines for buildID in order. It is used by the
// SSE endpoint to send history before switching to live lines.
func (b *Bus) Replay(ctx context.Context, buildID int64) ([]string, error) {
	if b.pool == nil {
		return nil, nil
	}
	rows, err := b.pool.Query(ctx,
		`SELECT line FROM build_logs WHERE build_id = $1 ORDER BY id`, buildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, err
		}
		out = append(out, line)
	}
	return out, rows.Err()
}
