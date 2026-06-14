// Package api wires the HTTP handlers and router for DeployLite.
//
// Endpoints:
//
//	POST /webhook/github                      GitHub push webhook (HMAC-validated)
//	POST /api/apps/{app}/deploy               trigger a build+deploy
//	POST /api/apps/{app}/rollback             redeploy the previous good image
//	GET  /api/apps                            list apps
//	GET  /api/apps/{app}/builds               build history
//	GET  /api/apps/{app}/deploys              deploy history
//	GET  /api/apps/{app}/live                 current live deploy
//	GET  /api/builds/{id}/logs/stream         SSE log stream (replay + live)
//	GET  /healthz                             liveness
//	GET  /readyz                              readiness (db ping)
//	ANY  /proxy/{app}/*                       reverse proxy to live container
//	GET  /                                    dashboard
package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/logbus"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/proxy"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/queue"
	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/store"
)

// Enqueuer submits jobs to the build/deploy queue.
type Enqueuer interface {
	Enqueue(job queue.Job) error
}

// Server holds dependencies for the HTTP handlers.
type Server struct {
	Store         *store.Store
	Bus           *logbus.Bus
	Queue         Enqueuer
	WebhookSecret string
	Logger        Logger
}

// Logger is the minimal structured logging surface the API needs.
type Logger interface {
	Info(msg string, kv ...any)
	Error(msg string, kv ...any)
}

// Routes builds the http.Handler with all routes registered. It uses the
// net/http 1.22+ pattern-based ServeMux (method + path wildcards).
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)

	mux.HandleFunc("POST /webhook/github", s.handleGitHubWebhook)

	mux.HandleFunc("GET /api/apps", s.handleListApps)
	mux.HandleFunc("POST /api/apps/{app}/deploy", s.handleDeploy)
	mux.HandleFunc("POST /api/apps/{app}/rollback", s.handleRollback)
	mux.HandleFunc("GET /api/apps/{app}/builds", s.handleListBuilds)
	mux.HandleFunc("GET /api/apps/{app}/deploys", s.handleListDeploys)
	mux.HandleFunc("GET /api/apps/{app}/live", s.handleLive)
	mux.HandleFunc("GET /api/builds/{id}/logs/stream", s.handleLogStream)

	// Reverse proxy to live containers.
	prox := proxy.New(s.Store)
	mux.Handle("/proxy/", prox)

	// Dashboard (embedded).
	mux.HandleFunc("GET /{$}", s.handleDashboard)

	return logging(s.Logger, mux)
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready", "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	f, err := webFS.Open("web/index.html")
	if err != nil {
		http.Error(w, "dashboard unavailable", http.StatusInternalServerError)
		return
	}
	defer func() { _ = f.Close() }()
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		http.Error(w, "dashboard unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Static embedded asset (no user data); ServeContent handles range/etag.
	http.ServeContent(w, r, "index.html", time.Time{}, rs)
}

func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request) {
	apps, err := s.Store.ListApps(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if apps == nil {
		apps = []store.App{}
	}
	writeJSON(w, http.StatusOK, apps)
}

func (s *Server) handleListBuilds(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	builds, err := s.Store.ListBuilds(r.Context(), app, 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if builds == nil {
		builds = []store.Build{}
	}
	writeJSON(w, http.StatusOK, builds)
}

func (s *Server) handleListDeploys(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	deploys, err := s.Store.ListDeploys(r.Context(), app, 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if deploys == nil {
		deploys = []store.Deploy{}
	}
	writeJSON(w, http.StatusOK, deploys)
}

func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	d, err := s.Store.CurrentLive(r.Context(), app)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no live deploy"})
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// deployRequest is the body of POST /api/apps/{app}/deploy.
type deployRequest struct {
	Commit string            `json:"commit"`
	Env    map[string]string `json:"env,omitempty"`
}

func (s *Server) handleDeploy(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	var req deployRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Commit) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "commit is required"})
		return
	}
	build, deploy, err := s.enqueueBuildDeploy(r.Context(), app, req.Commit, req.Env)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"app":       app,
		"commit":    req.Commit,
		"build_id":  build.ID,
		"deploy_id": deploy.ID,
		"status":    "queued",
	})
}

// enqueueBuildDeploy creates the build+deploy rows and enqueues the job.
func (s *Server) enqueueBuildDeploy(ctx context.Context, app, commit string, env map[string]string) (store.Build, store.Deploy, error) {
	if _, err := s.Store.GetApp(ctx, app); err != nil {
		return store.Build{}, store.Deploy{}, err
	}
	build, err := s.Store.CreateBuild(ctx, app, commit)
	if err != nil {
		return store.Build{}, store.Deploy{}, err
	}
	deploy, err := s.Store.CreateDeploy(ctx, store.Deploy{
		App:      app,
		BuildID:  build.ID,
		ImageTag: "",
		Version:  commit,
		Status:   store.StatusQueued,
	})
	if err != nil {
		return store.Build{}, store.Deploy{}, err
	}
	job := queue.Job{
		App:         app,
		Commit:      commit,
		BuildID:     build.ID,
		DeployID:    deploy.ID,
		EnvOverride: env,
	}
	if err := s.Queue.Enqueue(job); err != nil {
		return store.Build{}, store.Deploy{}, err
	}
	return build, deploy, nil
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")

	live, err := s.Store.CurrentLive(r.Context(), app)
	excludeID := int64(0)
	if err == nil {
		excludeID = live.ID
	}

	target, err := s.Store.LastSuccessfulDeployBefore(r.Context(), app, excludeID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no previous successful deploy to roll back to"})
		return
	}

	// Create a fresh build+deploy that redeploys the target's image.
	build, err := s.Store.CreateBuild(r.Context(), app, target.Version)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	deploy, err := s.Store.CreateDeploy(r.Context(), store.Deploy{
		App:      app,
		BuildID:  build.ID,
		ImageTag: target.ImageTag,
		Version:  target.Version,
		Status:   store.StatusQueued,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	job := queue.Job{
		App:             app,
		Commit:          target.Version,
		BuildID:         build.ID,
		DeployID:        deploy.ID,
		RollbackImage:   target.ImageTag,
		RollbackVersion: target.Version,
	}
	if err := s.Queue.Enqueue(job); err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"app":              app,
		"rollback_to":      target.Version,
		"build_id":         build.ID,
		"deploy_id":        deploy.ID,
		"status":           "queued",
		"source_deploy_id": target.ID,
	})
}

func (s *Server) handleLogStream(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Subscribe BEFORE replaying so we don't miss lines emitted in between.
	live, cancel := s.Bus.Subscribe(id)
	defer cancel()

	// Replay persisted history.
	if lines, err := s.Bus.Replay(r.Context(), id); err == nil {
		for _, line := range lines {
			writeSSE(w, line)
		}
		flusher.Flush()
	}

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case line, ok := <-live:
			if !ok {
				return
			}
			writeSSE(w, line)
			flusher.Flush()
		}
	}
}

func writeSSE(w http.ResponseWriter, line string) {
	// SSE content type is text/event-stream; the browser EventSource API
	// delivers each line as an opaque JS string and never parses it as HTML,
	// so HTML escaping does not apply here. CR/LF are stripped so a log line
	// cannot inject extra SSE fields.
	safe := strings.NewReplacer("\r", "", "\n", " ")
	// SSE data lines must not contain raw newlines; emit a single data: line.
	payload := []byte("data: " + safe.Replace(line) + "\n\n")
	_, _ = w.Write(payload) // nosemgrep
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
