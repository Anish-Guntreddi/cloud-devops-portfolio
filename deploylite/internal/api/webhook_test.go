package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/anish-guntreddi/cloud-devops-portfolio/deploylite/internal/queue"
)

func TestValidSignature(t *testing.T) {
	secret := "topsecret"
	body := []byte(`{"hello":"world"}`)
	good := "sha256=" + computeSignature(secret, body)

	cases := []struct {
		name   string
		secret string
		body   []byte
		header string
		want   bool
	}{
		{"valid", secret, body, good, true},
		{"wrong body", secret, []byte("tampered"), good, false},
		{"wrong secret", "other", body, good, false},
		{"missing prefix", secret, body, computeSignature(secret, body), false},
		{"empty header", secret, body, "", false},
		{"empty secret", "", body, good, false},
		{"garbage", secret, body, "sha256=zzzz", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := validSignature(tc.secret, tc.body, tc.header); got != tc.want {
				t.Fatalf("validSignature=%v want %v", got, tc.want)
			}
		})
	}
}

// captureEnqueuer records enqueued jobs for assertions.
type captureEnqueuer struct {
	jobs []queue.Job
	err  error
}

func (c *captureEnqueuer) Enqueue(j queue.Job) error {
	if c.err != nil {
		return c.err
	}
	c.jobs = append(c.jobs, j)
	return nil
}

func TestWebhookRejectsBadSignature(t *testing.T) {
	s := &Server{WebhookSecret: "secret", Queue: &captureEnqueuer{}}
	body := []byte(`{"repository":{"name":"sample"},"after":"abc","ref":"refs/heads/main"}`)
	req := httptest.NewRequest(http.MethodPost, "/webhook/github", bytes.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	req.Header.Set("X-GitHub-Event", "push")
	rec := httptest.NewRecorder()

	s.handleGitHubWebhook(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestWebhookIgnoresNonPushEvents(t *testing.T) {
	secret := "secret"
	enq := &captureEnqueuer{}
	s := &Server{WebhookSecret: secret, Queue: enq}
	body := []byte(`{"zen":"ping"}`)
	sig := "sha256=" + computeSignature(secret, body)
	req := httptest.NewRequest(http.MethodPost, "/webhook/github", bytes.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", sig)
	req.Header.Set("X-GitHub-Event", "ping")
	rec := httptest.NewRecorder()

	s.handleGitHubWebhook(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for non-push, got %d", rec.Code)
	}
	if len(enq.jobs) != 0 {
		t.Fatalf("non-push event should not enqueue, got %d jobs", len(enq.jobs))
	}
	var resp map[string]string
	_ = json.NewDecoder(rec.Body).Decode(&resp)
	if resp["status"] != "ignored" {
		t.Fatalf("expected ignored status, got %v", resp)
	}
}

// Ensure the signature-verification gate runs before any app lookup. A bad
// signature must be rejected without touching the store, so a nil store is safe
// here (the handler returns 401 before dereferencing it).
func TestWebhookSignatureCheckedBeforeStore(t *testing.T) {
	s := &Server{WebhookSecret: "secret", Queue: &captureEnqueuer{}, Store: nil}
	body := []byte(`{"repository":{"name":"sample"},"after":"abc"}`)
	req := httptest.NewRequest(http.MethodPost, "/webhook/github", bytes.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", "sha256=00")
	req.Header.Set("X-GitHub-Event", "push")
	rec := httptest.NewRecorder()

	// Must not panic on nil store; must reject.
	s.handleGitHubWebhook(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	_ = context.Background()
}
