// Package cache wraps Redis access (via go-redis) for LinkForge. The api uses it
// to increment per-code click counters; the worker drains them into Postgres.
package cache

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// ClickKeyPrefix is the Redis key namespace for per-code click counters.
const ClickKeyPrefix = "clicks:"

// Cache is a thin wrapper around a redis.Client.
type Cache struct {
	rdb *redis.Client
}

// Connect dials Redis at addr, retrying with a simple backoff so the process
// tolerates Redis starting after it. It returns once a PING succeeds or ctx is
// cancelled.
func Connect(ctx context.Context, addr string) (*Cache, error) {
	rdb := redis.NewClient(&redis.Options{
		Addr:         addr,
		DialTimeout:  3 * time.Second,
		ReadTimeout:  3 * time.Second,
		WriteTimeout: 3 * time.Second,
	})

	backoff := 500 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			_ = rdb.Close()
			return nil, ctx.Err()
		default:
		}
		pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := rdb.Ping(pingCtx).Err()
		cancel()
		if err == nil {
			return &Cache{rdb: rdb}, nil
		}
		select {
		case <-ctx.Done():
			_ = rdb.Close()
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

// Close releases the underlying client.
func (c *Cache) Close() error {
	return c.rdb.Close()
}

// Ping verifies Redis is reachable (used by readiness checks).
func (c *Cache) Ping(ctx context.Context) error {
	return c.rdb.Ping(ctx).Err()
}

// IncrClick increments the click counter for a code and returns the new value.
func (c *Cache) IncrClick(ctx context.Context, code string) (int64, error) {
	return c.rdb.Incr(ctx, ClickKeyPrefix+code).Result()
}

// ScanClickKeys returns all outstanding clicks:* keys. It walks the keyspace
// with SCAN so it never blocks Redis the way KEYS would.
func (c *Cache) ScanClickKeys(ctx context.Context) ([]string, error) {
	var (
		keys   []string
		cursor uint64
	)
	for {
		batch, next, err := c.rdb.Scan(ctx, cursor, ClickKeyPrefix+"*", 100).Result()
		if err != nil {
			return nil, err
		}
		keys = append(keys, batch...)
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return keys, nil
}

// GetDelCount atomically reads and deletes a click key, returning the count it
// held. A missing key yields 0 with no error. Using GETDEL means a concurrent
// IncrClick after the drain starts a fresh counter rather than losing a count.
func (c *Cache) GetDelCount(ctx context.Context, key string) (int64, error) {
	val, err := c.rdb.GetDel(ctx, key).Result()
	if err == redis.Nil {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse counter %q for key %q: %w", val, key, err)
	}
	return n, nil
}

// CodeFromKey strips the ClickKeyPrefix from a click key to recover the code.
func CodeFromKey(key string) string {
	if len(key) >= len(ClickKeyPrefix) && key[:len(ClickKeyPrefix)] == ClickKeyPrefix {
		return key[len(ClickKeyPrefix):]
	}
	return key
}
