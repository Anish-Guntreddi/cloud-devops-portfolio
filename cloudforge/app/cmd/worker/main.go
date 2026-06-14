// Command worker drains per-code click counters from Redis into Postgres on a
// fixed interval, and exposes health and metrics endpoints.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge/internal/cache"
	"github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge/internal/config"
	"github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge/internal/httpx"
	"github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge/internal/store"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// flushInterval is how often the worker drains click counters.
const flushInterval = 5 * time.Second

var clicksFlushed = promauto.NewCounter(prometheus.CounterOpts{
	Name: "linkforge_clicks_flushed_total",
	Help: "Total number of clicks flushed from Redis into Postgres.",
})

type worker struct {
	store *store.Store
	cache *cache.Cache
	log   *slog.Logger
}

func main() {
	log := httpx.NewLogger("worker")
	cfg := config.Load(8090)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Info("connecting dependencies", "database", redact(cfg.DatabaseURL), "redis", cfg.RedisAddr)

	st, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("postgres connect failed", "error", err.Error())
		os.Exit(1)
	}
	defer st.Close()

	// The api owns the migration, but running it here too is idempotent and lets
	// the worker start cleanly even if it wins the race.
	if err := st.Migrate(ctx); err != nil {
		log.Error("migration failed", "error", err.Error())
		os.Exit(1)
	}

	ch, err := cache.Connect(ctx, cfg.RedisAddr)
	if err != nil {
		log.Error("redis connect failed", "error", err.Error())
		os.Exit(1)
	}
	defer ch.Close()

	wk := &worker{store: st, cache: ch, log: log}

	// HTTP server for health and metrics.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		rctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := st.Ping(rctx); err != nil {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready", "postgres": err.Error()})
			return
		}
		if err := ch.Ping(rctx); err != nil {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready", "redis": err.Error()})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.Handle("GET /metrics", promhttp.Handler())

	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		log.Info("worker http listening", "port", cfg.Port)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "error", err.Error())
			stop()
		}
	}()

	// Drain loop.
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	log.Info("worker drain loop started", "interval", flushInterval.String())
	for {
		select {
		case <-ctx.Done():
			log.Info("shutting down")
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = httpServer.Shutdown(shutdownCtx)
			cancel()
			return
		case <-ticker.C:
			if n := wk.drainOnce(ctx); n > 0 {
				log.Info("flushed clicks", "count", n)
			}
		}
	}
}

// drainOnce scans for all clicks:* keys and folds each into Postgres. It returns
// the total number of clicks flushed in this pass.
func (w *worker) drainOnce(ctx context.Context) int64 {
	scanCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	keys, err := w.cache.ScanClickKeys(scanCtx)
	if err != nil {
		w.log.Error("scan click keys failed", "error", err.Error())
		return 0
	}

	var total int64
	for _, key := range keys {
		code := cache.CodeFromKey(key)

		// Atomically take the current count and reset the key.
		n, err := w.cache.GetDelCount(scanCtx, key)
		if err != nil {
			w.log.Error("getdel failed", "error", err.Error(), "key", key)
			continue
		}
		if n == 0 {
			continue
		}

		affected, err := w.store.AddClicks(scanCtx, code, n)
		if err != nil {
			// We already removed the counter; re-add it so the count is not lost
			// and a later pass retries the database write.
			for i := int64(0); i < n; i++ {
				if _, rerr := w.cache.IncrClick(scanCtx, code); rerr != nil {
					w.log.Error("requeue click failed", "error", rerr.Error(), "code", code)
					break
				}
			}
			w.log.Error("add clicks failed", "error", err.Error(), "code", code)
			continue
		}
		if affected == 0 {
			// Code no longer exists in Postgres; drop the orphan count.
			w.log.Info("dropping clicks for unknown code", "code", code, "count", n)
			continue
		}

		clicksFlushed.Add(float64(n))
		total += n
	}
	return total
}

// redact hides the password in a database URL for logging.
func redact(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return "postgres://<redacted>"
	}
	if u.User != nil {
		u.User = url.User(u.User.Username())
	}
	return u.String()
}
