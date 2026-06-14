// Package config loads runtime configuration from the environment.
package config

import (
	"fmt"
	"os"
	"strings"
)

// Config holds all runtime configuration for the DeployLite orchestrator.
type Config struct {
	// Port is the TCP port the HTTP server listens on.
	Port string
	// DatabaseURL is the Postgres connection string (pgx-compatible DSN/URL).
	DatabaseURL string
	// WebhookSecret is the shared secret used to validate GitHub HMAC signatures.
	WebhookSecret string
	// DockerHost, if set, overrides the DOCKER_HOST used by the docker CLI
	// (passed through to docker build/run/inspect invocations).
	DockerHost string
}

// Load reads configuration from the process environment, applying defaults.
// It returns an error only when a required value is missing.
func Load() (Config, error) {
	c := Config{
		Port:          getenv("PORT", "9000"),
		DatabaseURL:   os.Getenv("DATABASE_URL"),
		WebhookSecret: os.Getenv("WEBHOOK_SECRET"),
		DockerHost:    os.Getenv("DOCKER_HOST"),
	}

	if strings.TrimSpace(c.DatabaseURL) == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}
	if strings.TrimSpace(c.WebhookSecret) == "" {
		// A webhook secret is required so HMAC validation is always meaningful.
		return Config{}, fmt.Errorf("WEBHOOK_SECRET is required")
	}
	return c, nil
}

// Addr returns the listen address (":PORT") for http.Server.
func (c Config) Addr() string {
	return ":" + c.Port
}

func getenv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
