package main

import (
	"os"
	"strconv"
	"time"
)

// Config holds runtime configuration for the auth service.
type Config struct {
	// ListenAddr is the HTTP bind address. Defaults to ":8080".
	ListenAddr string

	// RedisURL enables cross-replica counter sharing when set. When empty, the
	// service uses an in-process store (suitable for single-replica deployments).
	RedisURL string

	// KubeconfigPath is consulted when in-cluster config is unavailable.
	KubeconfigPath string

	// EntitlementCacheNamespace scopes the entitlement watch. Empty means all
	// namespaces.
	EntitlementCacheNamespace string

	// DefaultConcurrency applies when a TokenEntitlement omits spec.resources.concurrency.
	DefaultConcurrency int32

	// MaxAuthLatencyMs is logged as a warning when exceeded on the hot path.
	MaxAuthLatencyMs int

	// SpotRetryAfter is the Retry-After hint returned with HTTP 429 for spot
	// throttle responses.
	SpotRetryAfter time.Duration

	// APIKeyBindingTTL controls how long API key → entitlement mappings are kept.
	// Used to attribute the LiteLLM completion callback to the right entitlement
	// when the request_id path is unavailable.
	APIKeyBindingTTL time.Duration
}

// LoadConfig reads config from environment variables.
func LoadConfig() *Config {
	return &Config{
		ListenAddr:                envString("LISTEN_ADDR", ":8080"),
		RedisURL:                  os.Getenv("REDIS_URL"),
		KubeconfigPath:            os.Getenv("KUBECONFIG_PATH"),
		EntitlementCacheNamespace: os.Getenv("WATCH_NAMESPACE"),
		DefaultConcurrency:        int32(envInt("DEFAULT_CONCURRENCY", 4)),
		MaxAuthLatencyMs:          envInt("MAX_AUTH_LATENCY_MS", 100),
		SpotRetryAfter:            envDuration("SPOT_RETRY_AFTER", 1*time.Second),
		APIKeyBindingTTL:          envDuration("API_KEY_BINDING_TTL", 24*time.Hour),
	}
}

func envString(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}
