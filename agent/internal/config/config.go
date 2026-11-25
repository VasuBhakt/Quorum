// Package config provides centralized, typed configuration for the Quorum service.
// Every operational parameter, timeout, threshold, and external endpoint is defined
// here and loaded from environment variables with safe defaults.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config encapsulates all runtime configuration for the Quorum agent service.
type Config struct {
	// Port is the HTTP port the service listens on.
	Port string

	// ForgeAppID is the trusted Forge App ARI (aud claim in Forge Invocation Tokens).
	// Incoming tokens with mismatched audience or app.id are rejected.
	ForgeAppID string

	// JWKSURL is the Atlassian public key set endpoint for verifying Forge Invocation Tokens.
	JWKSURL string

	// JWKSCacheTTL is the duration public keys are cached before refreshing from the JWKS endpoint.
	JWKSCacheTTL time.Duration

	// HTTPClientTimeout is the default timeout for external HTTP calls (e.g. Jira REST API).
	HTTPClientTimeout time.Duration

	// SkipFITVerification allows disabling token signature verification in local integration tests.
	// MUST remain false in all production and staging environments.
	SkipFITVerification bool

	// DatabasePath is the path to the SQLite database file for durable persistence (e.g. "quorum.db" or ":memory:").
	// If empty, an in-memory task store is used.
	DatabasePath string

	// SSEKeepaliveInterval is the interval between SSE keepalive comments (": keepalive\n\n")
	// sent on active streams to prevent reverse proxies from closing idle connections.
	SSEKeepaliveInterval time.Duration

	// SSESubscriberBufferSize is the per-subscriber channel buffer capacity for live SSE events.
	SSESubscriberBufferSize int
}

// Load reads configuration from environment variables, falling back to sensible defaults.
// It returns an error if any required variable has an invalid format.
func Load() (*Config, error) {
	cfg := &Config{
		Port:                    getEnv("PORT", "3000"),
		ForgeAppID:              getEnv("FORGE_APP_ID", "ari:cloud:ecosystem::app/021e1d66-e13e-4268-b459-94af2a451069"),
		JWKSURL:                 getEnv("FORGE_JWKS_URL", "https://forge.cdn.prod.atlassian-dev.net/.well-known/jwks.json"),
		JWKSCacheTTL:            getDurationEnv("FORGE_JWKS_CACHE_TTL", 1*time.Hour),
		HTTPClientTimeout:       getDurationEnv("HTTP_CLIENT_TIMEOUT", 10*time.Second),
		SkipFITVerification:     getBoolEnv("SKIP_FIT_VERIFICATION", false),
		DatabasePath:            getEnv("DATABASE_PATH", ""),
		SSEKeepaliveInterval:    getDurationEnv("SSE_KEEPALIVE_INTERVAL", 15*time.Second),
		SSESubscriberBufferSize: getIntEnv("SSE_SUBSCRIBER_BUFFER_SIZE", 64),
	}

	if cfg.Port == "" {
		return nil, fmt.Errorf("PORT cannot be empty")
	}
	if cfg.ForgeAppID == "" {
		return nil, fmt.Errorf("FORGE_APP_ID cannot be empty")
	}

	return cfg, nil
}

// getEnv retrieves an environment variable or returns the fallback if unset.
func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

// getDurationEnv parses an environment variable as a time.Duration or returns fallback.
func getDurationEnv(key string, fallback time.Duration) time.Duration {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	d, err := time.ParseDuration(val)
	if err != nil {
		return fallback
	}
	return d
}

// getBoolEnv parses an environment variable as a boolean or returns fallback.
func getBoolEnv(key string, fallback bool) bool {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	b, err := strconv.ParseBool(val)
	if err != nil {
		return fallback
	}
	return b
}

// getIntEnv parses an environment variable as an integer or returns fallback.
func getIntEnv(key string, fallback int) int {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	n, err := strconv.Atoi(val)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}
