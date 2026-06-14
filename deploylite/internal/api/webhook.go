package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// githubPushEvent is the minimal subset of a GitHub push payload we use.
type githubPushEvent struct {
	Ref        string `json:"ref"`
	After      string `json:"after"`
	Repository struct {
		Name string `json:"name"`
	} `json:"repository"`
}

const maxWebhookBody = 5 << 20 // 5 MiB

// handleGitHubWebhook validates the X-Hub-Signature-256 HMAC over the raw body
// using WebhookSecret, parses a push event, and enqueues a build+deploy for the
// matching app (repository.name). It returns 202 on success.
func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	sig := r.Header.Get("X-Hub-Signature-256")
	if !validSignature(s.WebhookSecret, body, sig) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid signature"})
		return
	}

	// Only act on push events; ack others so GitHub doesn't retry.
	if ev := r.Header.Get("X-GitHub-Event"); ev != "" && ev != "push" {
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "ignored", "event": ev})
		return
	}

	var push githubPushEvent
	if err := json.Unmarshal(body, &push); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("parse push event: %w", err))
		return
	}
	app := push.Repository.Name
	if strings.TrimSpace(app) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing repository.name"})
		return
	}
	commit := push.After
	if strings.TrimSpace(commit) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing after (commit sha)"})
		return
	}

	build, deploy, err := s.enqueueBuildDeploy(r.Context(), app, commit, nil)
	if err != nil {
		// Unknown app or queue problem; surface as 404/400.
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error(), "app": app})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"app":       app,
		"ref":       push.Ref,
		"commit":    commit,
		"build_id":  build.ID,
		"deploy_id": deploy.ID,
		"status":    "queued",
	})
}

// validSignature returns true if the "sha256=<hex>" signature in header is a
// valid HMAC-SHA256 of body keyed by secret. Comparison is constant time.
func validSignature(secret string, body []byte, header string) bool {
	if secret == "" || header == "" {
		return false
	}
	const prefix = "sha256="
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	want := computeSignature(secret, body)
	got := strings.TrimPrefix(header, prefix)
	// hmac.Equal handles length-independent constant-time comparison.
	return hmac.Equal([]byte(want), []byte(got))
}

// computeSignature returns the lowercase hex HMAC-SHA256 of body under secret.
func computeSignature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
