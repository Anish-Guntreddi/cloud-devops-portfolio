// Package httpx contains small HTTP helpers shared by the api and worker:
// a JSON structured logger to stdout and JSON response helpers.
package httpx

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
)

// NewLogger returns a slog.Logger that emits JSON lines to stdout. Every
// LinkForge process logs structured JSON so logs are machine-parseable in the
// cluster.
func NewLogger(component string) *slog.Logger {
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})
	return slog.New(h).With("component", component)
}

// WriteJSON serializes v as JSON with the given status code.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError writes a JSON {"error":"..."} body with the given status code.
func WriteError(w http.ResponseWriter, status int, msg string) {
	WriteJSON(w, status, map[string]string{"error": msg})
}
