// Package config loads and validates trip service configuration.
package config

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

// Config contains application settings loaded from environment variables.
type Config struct {
	KafkaPublishTimeout   time.Duration `env:"KAFKA_PUBLISH_TIMEOUT" envDefault:"5s"`
	PushRetryMaxAttempts  int           `env:"PUSH_RETRY_MAX_ATTEMPTS" envDefault:"3"`
	PushBackoffInitial    time.Duration `env:"PUSH_BACKOFF_INITIAL" envDefault:"100ms"`
	PushBackoffMax        time.Duration `env:"PUSH_BACKOFF_MAX" envDefault:"2s"`
	PushBackoffMultiplier float64       `env:"PUSH_BACKOFF_MULTIPLIER" envDefault:"2"`
	PushBackoffJitter     float64       `env:"PUSH_BACKOFF_JITTER" envDefault:"0.2"`
	PushRateLimitRPS      float64       `env:"PUSH_RATE_LIMIT_RPS" envDefault:"10"`
	PushRateLimitBurst    int           `env:"PUSH_RATE_LIMIT_BURST" envDefault:"10"`
	PushTaskTimeout       time.Duration `env:"PUSH_TASK_TIMEOUT" envDefault:"3s"`
	PushBreakerFailures   int           `env:"PUSH_BREAKER_FAILURES" envDefault:"5"`
	PushBreakerSuccesses  int           `env:"PUSH_BREAKER_SUCCESSES" envDefault:"2"`
	PushBreakerPause      time.Duration `env:"PUSH_BREAKER_PAUSE" envDefault:"10s"`
	CacheShards           int           `env:"CACHE_SHARDS" envDefault:"16"`
	CacheMaxEntries       int           `env:"CACHE_MAX_ENTRIES" envDefault:"10000"`
	CacheTTL              time.Duration `env:"CACHE_TTL" envDefault:"30s"`

	GRPCAddr              string        `env:"GRPC_ADDR" envDefault:":9091"`
	BrokerBrokers         string        `env:"BROKER_BROKERS"`
	TripEventsTopic       string        `env:"TRIP_EVENTS_TOPIC" envDefault:"trip.events.v1"`
	TripCommandsTopic     string        `env:"TRIP_COMMANDS_TOPIC" envDefault:"trip.commands.v1"`
	TripCommandsDLQTopic  string        `env:"TRIP_COMMANDS_DLQ_TOPIC" envDefault:"trip.commands.v1.dlq"`
	ConsumerGroup         string        `env:"CONSUMER_GROUP" envDefault:"trip-service"`
	PositionCheckInterval time.Duration `env:"POSITION_CHECK_INTERVAL" envDefault:"30s"`
	PositionStaleAfter    time.Duration `env:"POSITION_STALE_AFTER" envDefault:"60s"`
	PositionWorkers       int           `env:"POSITION_WORKERS" envDefault:"4"`
	PositionQueueSize     int           `env:"POSITION_QUEUE_SIZE" envDefault:"100"`
	PositionScanBatchSize int           `env:"POSITION_SCAN_BATCH_SIZE" envDefault:"100"`
	PushHTTPURL           string        `env:"PUSH_HTTP_URL"`
	PushGRPCAddr          string        `env:"PUSH_GRPC_ADDR"`
	PushRequestTimeout    time.Duration `env:"PUSH_REQUEST_TIMEOUT" envDefault:"1s"`

	HTTPAddr                string        `env:"HTTP_ADDR,required,notEmpty"`
	HTTPReadTimeout         time.Duration `env:"HTTP_READ_TIMEOUT" envDefault:"5s"`
	HTTPReadHeaderTimeout   time.Duration `env:"HTTP_READ_HEADER_TIMEOUT" envDefault:"5s"`
	HTTPWriteTimeout        time.Duration `env:"HTTP_WRITE_TIMEOUT" envDefault:"10s"`
	HTTPIdleTimeout         time.Duration `env:"HTTP_IDLE_TIMEOUT" envDefault:"1m"`
	DatabaseURL             string        `env:"DATABASE_URL,required,notEmpty"`
	LogLevel                string        `env:"LOG_LEVEL,required,notEmpty"`
	ShutdownTimeout         time.Duration `env:"SHUTDOWN_TIMEOUT,required,notEmpty"`
	DatabaseMaxConns        int32         `env:"DATABASE_MAX_CONNS,required,notEmpty"`
	DatabaseMinConns        int32         `env:"DATABASE_MIN_CONNS,required,notEmpty"`
	DatabaseConnectTimeout  time.Duration `env:"DATABASE_CONNECT_TIMEOUT,required,notEmpty"`
	DatabaseQueryTimeout    time.Duration `env:"DATABASE_QUERY_TIMEOUT,required,notEmpty"`
	DatabaseMaxConnLifetime time.Duration `env:"DATABASE_MAX_CONN_LIFETIME,required,notEmpty"`
	OTELServiceName         string        `env:"OTEL_SERVICE_NAME,required,notEmpty"`
	OTELExporterEndpoint    string        `env:"OTEL_EXPORTER_OTLP_ENDPOINT,required,notEmpty"`
	OTELExporterProtocol    string        `env:"OTEL_EXPORTER_OTLP_PROTOCOL,required,notEmpty"`
	OTELResourceAttributes  string        `env:"OTEL_RESOURCE_ATTRIBUTES,required,notEmpty"`
	OTELTracesSampler       string        `env:"OTEL_TRACES_SAMPLER,required,notEmpty"`
}

// Load reads and validates the required service configuration from the environment.
func Load() (Config, error) {
	// Preserve the previous behavior: ignore surrounding whitespace, and treat
	// whitespace-only values as absent (including for optional defaults).
	environment := make(map[string]string)

	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		if value = strings.TrimSpace(value); value != "" {
			environment[name] = value
		}
	}

	cfg, err := env.ParseAsWithOptions[Config](env.Options{Environment: environment})
	if err != nil {
		return Config{}, fmt.Errorf("load environment configuration: %w", err)
	}

	if cfg.PushHTTPURL == "" && cfg.PushGRPCAddr == "" {
		return Config{}, fmt.Errorf("PUSH_GRPC_ADDR or PUSH_HTTP_URL is required")
	}

	for _, timeout := range []struct {
		name  string
		value time.Duration
	}{
		{"POSITION_CHECK_INTERVAL", cfg.PositionCheckInterval},
		{"POSITION_STALE_AFTER", cfg.PositionStaleAfter},
		{"PUSH_REQUEST_TIMEOUT", cfg.PushRequestTimeout},
		{"HTTP_READ_TIMEOUT", cfg.HTTPReadTimeout},
		{"HTTP_READ_HEADER_TIMEOUT", cfg.HTTPReadHeaderTimeout},
		{"HTTP_WRITE_TIMEOUT", cfg.HTTPWriteTimeout},
		{"HTTP_IDLE_TIMEOUT", cfg.HTTPIdleTimeout},
		{"SHUTDOWN_TIMEOUT", cfg.ShutdownTimeout},
		{"DATABASE_CONNECT_TIMEOUT", cfg.DatabaseConnectTimeout},
		{"DATABASE_QUERY_TIMEOUT", cfg.DatabaseQueryTimeout},
		{"DATABASE_MAX_CONN_LIFETIME", cfg.DatabaseMaxConnLifetime},
	} {
		if timeout.value <= 0 {
			return Config{}, fmt.Errorf("%s must be greater than zero", timeout.name)
		}
	}

	if cfg.PositionWorkers < 1 || cfg.PositionQueueSize < 1 || cfg.PositionScanBatchSize < 1 {
		return Config{}, fmt.Errorf("position workers, queue size and batch size must be positive")
	}

	if err := cfg.validateResilience(); err != nil {
		return Config{}, err
	}

	cfg.LogLevel = strings.ToLower(cfg.LogLevel)
	switch cfg.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return Config{}, fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error; got %q", cfg.LogLevel)
	}

	if cfg.DatabaseMaxConns < 1 {
		return Config{}, fmt.Errorf("DATABASE_MAX_CONNS must be greater than zero")
	}

	if cfg.DatabaseMinConns < 0 || cfg.DatabaseMinConns > cfg.DatabaseMaxConns {
		return Config{}, fmt.Errorf("DATABASE_MIN_CONNS must be between zero and DATABASE_MAX_CONNS")
	}

	switch cfg.OTELExporterProtocol {
	case "http/protobuf", "grpc":
	default:
		return Config{}, fmt.Errorf("OTEL_EXPORTER_OTLP_PROTOCOL must be http/protobuf or grpc; got %q", cfg.OTELExporterProtocol)
	}

	switch cfg.OTELTracesSampler {
	case "always_on", "always_off", "parentbased_always_on", "parentbased_always_off":
	default:
		return Config{}, fmt.Errorf("OTEL_TRACES_SAMPLER must be one of always_on, always_off, parentbased_always_on, parentbased_always_off; got %q", cfg.OTELTracesSampler)
	}

	return cfg, nil
}

func (cfg Config) validateResilience() error {
	checks := []struct {
		name  string
		valid bool
	}{
		{"KAFKA_PUBLISH_TIMEOUT", cfg.KafkaPublishTimeout > 0},
		{"PUSH_RETRY_MAX_ATTEMPTS", cfg.PushRetryMaxAttempts > 0},
		{"PUSH_BACKOFF_INITIAL", cfg.PushBackoffInitial > 0},
		{"PUSH_BACKOFF_MAX (must be >= initial)", cfg.PushBackoffMax >= cfg.PushBackoffInitial},
		{"PUSH_BACKOFF_MULTIPLIER (must be finite and >= 1)", finite(cfg.PushBackoffMultiplier) && cfg.PushBackoffMultiplier >= 1},
		{"PUSH_BACKOFF_JITTER (must be in [0,1])", finite(cfg.PushBackoffJitter) && cfg.PushBackoffJitter >= 0 && cfg.PushBackoffJitter <= 1},
		{"PUSH_RATE_LIMIT_RPS", finite(cfg.PushRateLimitRPS) && cfg.PushRateLimitRPS > 0},
		{"PUSH_RATE_LIMIT_BURST", cfg.PushRateLimitBurst > 0},
		{"PUSH_TASK_TIMEOUT", cfg.PushTaskTimeout > 0},
		{"PUSH_BREAKER_FAILURES", cfg.PushBreakerFailures > 0},
		{"PUSH_BREAKER_SUCCESSES", cfg.PushBreakerSuccesses > 0},
		{"PUSH_BREAKER_PAUSE", cfg.PushBreakerPause > 0},
		{"CACHE_SHARDS", cfg.CacheShards > 0},
		{"CACHE_MAX_ENTRIES (must cover all shards)", cfg.CacheMaxEntries >= cfg.CacheShards},
		{"CACHE_TTL", cfg.CacheTTL > 0},
	}
	for _, check := range checks {
		if !check.valid {
			return fmt.Errorf("invalid %s: expected a positive value within the documented bounds", check.name)
		}
	}

	return nil
}
func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
