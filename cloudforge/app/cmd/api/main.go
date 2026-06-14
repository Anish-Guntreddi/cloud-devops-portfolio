// Command api is the LinkForge HTTP API: it creates short links, lists them,
// and serves redirects while counting clicks in Redis.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge/internal/cache"
	"github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge/internal/config"
	"github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge/internal/httpx"
	"github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge/internal/shortcode"
	"github.com/anish-guntreddi/cloud-devops-portfolio/cloudforge/internal/store"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	linksCreated = promauto.NewCounter(prometheus.CounterOpts{
		Name: "linkforge_links_created_total",
		Help: "Total number of short links created.",
	})
	redirects = promauto.NewCounter(prometheus.CounterOpts{
		Name: "linkforge_redirects_total",
		Help: "Total number of redirects served.",
	})
)

type server struct {
	store *store.Store
	cache *cache.Cache
	log   *slog.Logger
}

func main() {
	log := httpx.NewLogger("api")
	cfg := config.Load(8080)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Info("connecting dependencies", "database", redact(cfg.DatabaseURL), "redis", cfg.RedisAddr)

	st, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("postgres connect failed", "error", err.Error())
		os.Exit(1)
	}
	defer st.Close()

	if err := st.Migrate(ctx); err != nil {
		log.Error("migration failed", "error", err.Error())
		os.Exit(1)
	}
	log.Info("migration applied")

	ch, err := cache.Connect(ctx, cfg.RedisAddr)
	if err != nil {
		log.Error("redis connect failed", "error", err.Error())
		os.Exit(1)
	}
	defer ch.Close()

	srv := &server{store: st, cache: ch, log: log}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", srv.healthz)
	mux.HandleFunc("GET /readyz", srv.readyz)
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("POST /api/links", srv.createLink)
	mux.HandleFunc("GET /api/links", srv.listLinks)
	mux.HandleFunc("GET /r/{code}", srv.redirect)

	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           logMiddleware(log, mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Info("api listening", "port", cfg.Port)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "error", err.Error())
			stop()
		}
	}()

	<-ctx.Done()
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
}

func (s *server) healthz(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready", "postgres": err.Error()})
		return
	}
	if err := s.cache.Ping(ctx); err != nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready", "redis": err.Error()})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

type createReq struct {
	URL string `json:"url"`
}

type createResp struct {
	Code     string `json:"code"`
	ShortURL string `json:"short_url"`
}

func (s *server) createLink(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if !validURL(req.URL) {
		httpx.WriteError(w, http.StatusBadRequest, "url must be a valid http(s) URL")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Generate a unique code, retrying on the rare collision.
	var code string
	const maxAttempts = 5
	for attempt := 0; attempt < maxAttempts; attempt++ {
		c, err := shortcode.New()
		if err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "could not generate code")
			return
		}
		if err := s.store.CreateLink(ctx, c, req.URL); err != nil {
			if store.IsUniqueViolation(err) {
				continue // collision, try again
			}
			s.log.Error("insert link failed", "error", err.Error())
			httpx.WriteError(w, http.StatusInternalServerError, "could not store link")
			return
		}
		code = c
		break
	}
	if code == "" {
		httpx.WriteError(w, http.StatusInternalServerError, "could not allocate unique code")
		return
	}

	linksCreated.Inc()
	resp := createResp{Code: code, ShortURL: shortURLFor(r, code)}
	httpx.WriteJSON(w, http.StatusCreated, resp)
}

func (s *server) listLinks(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	links, err := s.store.ListRecent(ctx, 50)
	if err != nil {
		s.log.Error("list links failed", "error", err.Error())
		httpx.WriteError(w, http.StatusInternalServerError, "could not list links")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"links": links})
}

func (s *server) redirect(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if code == "" {
		httpx.WriteError(w, http.StatusBadRequest, "missing code")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	dest, err := s.store.GetURL(ctx, code)
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, "unknown code")
		return
	}
	if err != nil {
		s.log.Error("lookup failed", "error", err.Error(), "code", code)
		httpx.WriteError(w, http.StatusInternalServerError, "lookup failed")
		return
	}

	// Best-effort click count; never fail the redirect on a cache hiccup.
	if _, err := s.cache.IncrClick(ctx, code); err != nil {
		s.log.Error("incr click failed", "error", err.Error(), "code", code)
	}
	redirects.Inc()

	http.Redirect(w, r, dest, http.StatusFound)
}

// shortURLFor builds the absolute short URL for a code, honoring the
// X-Forwarded-Host/Proto headers the ingress sets.
func shortURLFor(r *http.Request, code string) string {
	scheme := "http"
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		scheme = proto
	} else if r.TLS != nil {
		scheme = "https"
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	return fmt.Sprintf("%s://%s/r/%s", scheme, host, code)
}

func validURL(s string) bool {
	if s == "" || len(s) > 2048 {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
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

// logMiddleware emits one structured JSON line per request.
func logMiddleware(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		log.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}
