// Package config parses runtime configuration from environment variables.
// It is shared by the api and worker binaries so both read the same knobs.
package config

import (
	"os"
	"strconv"
)

// Config holds the runtime configuration for a LinkForge process.
type Config struct {
	// DatabaseURL is a libpq/pgx connection string for Postgres.
	DatabaseURL string
	// RedisAddr is the host:port of the Redis server.
	RedisAddr string
	// Port is the TCP port the HTTP server listens on.
	Port int
}

// Load reads configuration from the environment, applying sane defaults so the
// binaries are runnable locally without any environment at all.
//
//	DATABASE_URL  default: postgres://linkforge:linkforge@localhost:5432/linkforge?sslmode=disable
//	REDIS_ADDR    default: localhost:6379
//	PORT          default: defaultPort (8080 for api, 8090 for worker)
func Load(defaultPort int) Config {
	return Config{
		DatabaseURL: getEnv("DATABASE_URL", "postgres://linkforge:linkforge@localhost:5432/linkforge?sslmode=disable"),
		RedisAddr:   getEnv("REDIS_ADDR", "localhost:6379"),
		Port:        getEnvInt("PORT", defaultPort),
	}
}

func getEnv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}
