package config

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoad(t *testing.T) {
	const (
		shutdownTimeout = "SHUTDOWN_TIMEOUT"
		invalid         = "invalid"
	)

	values := map[string]string{
		"PUSH_HTTP_URL": "http://localhost:8090", "HTTP_ADDR": " :8080 ", "DATABASE_URL": " postgres://localhost/db ",
		"LOG_LEVEL": " INFO ", shutdownTimeout: "10s",
		"DATABASE_MAX_CONNS": "10", "DATABASE_MIN_CONNS": "0",
		"DATABASE_CONNECT_TIMEOUT": "5s", "DATABASE_QUERY_TIMEOUT": "5s",
		"DATABASE_MAX_CONN_LIFETIME": "1h", "OTEL_SERVICE_NAME": "trip",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "localhost:4317", "OTEL_EXPORTER_OTLP_PROTOCOL": "grpc",
		"OTEL_RESOURCE_ATTRIBUTES": "service.namespace=trips", "OTEL_TRACES_SAMPLER": "always_on",
		"HTTP_READ_TIMEOUT": " ", "HTTP_READ_HEADER_TIMEOUT": "", "HTTP_WRITE_TIMEOUT": "", "HTTP_IDLE_TIMEOUT": "",
	}
	for name, value := range values {
		t.Setenv(name, value)
	}

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, ":8080", cfg.HTTPAddr)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, 5*time.Second, cfg.HTTPReadTimeout)
	assert.Equal(t, time.Minute, cfg.HTTPIdleTimeout)

	for _, tc := range []struct{ name, value string }{
		{"HTTP_ADDR", "  "},
		{shutdownTimeout, invalid},
		{"HTTP_WRITE_TIMEOUT", "0s"},
		{"DATABASE_MAX_CONNS", "0"},
		{"DATABASE_MIN_CONNS", "11"},
		{"OTEL_EXPORTER_OTLP_PROTOCOL", invalid},
		{"OTEL_TRACES_SAMPLER", invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)

			_, err := Load()
			require.Error(t, err)

			if tc.name == shutdownTimeout {
				assert.Contains(t, err.Error(), "ShutdownTimeout")
			} else {
				assert.Contains(t, err.Error(), tc.name)
			}
		})
	}
}

func TestResilienceValidation(t *testing.T) {
	valid := Config{
		KafkaPublishTimeout: time.Second, PushRetryMaxAttempts: 3, PushBackoffInitial: time.Millisecond,
		PushBackoffMax: time.Second, PushBackoffMultiplier: 2, PushBackoffJitter: .2,
		PushRateLimitRPS: 10, PushRateLimitBurst: 2, PushTaskTimeout: time.Second,
		PushBreakerFailures: 2, PushBreakerSuccesses: 1, PushBreakerPause: time.Second,
		CacheShards: 4, CacheMaxEntries: 100, CacheTTL: time.Second,
	}
	require.NoError(t, valid.validateResilience())

	for _, tt := range []struct {
		name   string
		change func(*Config)
	}{
		{"PUSH_RETRY_MAX_ATTEMPTS", func(c *Config) { c.PushRetryMaxAttempts = 0 }},
		{"PUSH_BACKOFF_MAX", func(c *Config) { c.PushBackoffMax = time.Nanosecond }},
		{"PUSH_BACKOFF_JITTER", func(c *Config) { c.PushBackoffJitter = 2 }},
		{"PUSH_RATE_LIMIT_RPS", func(c *Config) { c.PushRateLimitRPS = 0 }},
		{"PUSH_BACKOFF_MULTIPLIER", func(c *Config) { c.PushBackoffMultiplier = math.NaN() }},
		{"CACHE_MAX_ENTRIES", func(c *Config) { c.CacheMaxEntries = 1 }},
		{"CACHE_TTL", func(c *Config) { c.CacheTTL = 0 }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid
			tt.change(&cfg)
			require.ErrorContains(t, cfg.validateResilience(), tt.name)
		})
	}
}
