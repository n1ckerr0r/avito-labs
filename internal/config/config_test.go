package config

import (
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
