// Package container is the single place that creates and wires dependencies.
package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/n1ckerr0r/avito-labs/internal/config"
	"github.com/n1ckerr0r/avito-labs/internal/consumer/tripcommands"
	"github.com/n1ckerr0r/avito-labs/internal/gateway/push"
	api "github.com/n1ckerr0r/avito-labs/internal/generated"
	trippb "github.com/n1ckerr0r/avito-labs/internal/generated/trip/v1"
	grpcserver "github.com/n1ckerr0r/avito-labs/internal/grpc/trip"
	router "github.com/n1ckerr0r/avito-labs/internal/http"
	"github.com/n1ckerr0r/avito-labs/internal/http/middleware"
	createhttp "github.com/n1ckerr0r/avito-labs/internal/http/trip/create"
	finishhttp "github.com/n1ckerr0r/avito-labs/internal/http/trip/finish"
	gethttp "github.com/n1ckerr0r/avito-labs/internal/http/trip/get"
	positionhttp "github.com/n1ckerr0r/avito-labs/internal/http/trip/positions"
	"github.com/n1ckerr0r/avito-labs/internal/infra/cache"
	"github.com/n1ckerr0r/avito-labs/internal/infra/kafka"
	"github.com/n1ckerr0r/avito-labs/internal/infra/postgres"
	"github.com/n1ckerr0r/avito-labs/internal/infra/postgres/transaction"
	"github.com/n1ckerr0r/avito-labs/internal/infra/resilience"
	"github.com/n1ckerr0r/avito-labs/internal/infra/telemetry"
	"github.com/n1ckerr0r/avito-labs/internal/positionstream"
	positionrepo "github.com/n1ckerr0r/avito-labs/internal/repository/positions"
	repotrip "github.com/n1ckerr0r/avito-labs/internal/repository/trip"
	createuc "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/create"
	finishuc "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/finish"
	"github.com/n1ckerr0r/avito-labs/internal/usecase/trip/finishnotify"
	getuc "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/get"
	positionuc "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/positions"
	"github.com/n1ckerr0r/avito-labs/internal/worker/positions"
)

const meterName = "trip-service"

type Container struct {
	Logger      *slog.Logger
	Server      *http.Server
	GRPC        *grpc.Server
	StopStreams func()
	Close       func(ctx context.Context) error
}

// New wires every dependency; ctx is the application's lifetime context.
func New(ctx context.Context, cfg config.Config) (*Container, error) {
	logger := telemetry.NewLogger(cfg.LogLevel).With("service", cfg.OTELServiceName)
	slog.SetDefault(logger)

	otelProviders, err := telemetry.Setup(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("setup telemetry: %w", err)
	}

	pool, err := postgres.OpenPool(ctx, cfg, otelProviders.TracerProvider, otelProviders.MeterProvider)
	if err != nil {
		return nil, fmt.Errorf("open postgres pool: %w", err)
	}

	meter := otelProviders.MeterProvider.Meter(meterName)

	tripMetrics, err := telemetry.NewTripMetrics(meter)
	if err != nil {
		return nil, fmt.Errorf("build trip metrics: %w", err)
	}

	activeRequests, err := meter.Int64UpDownCounter("http.server.active_requests",
		metric.WithDescription("Number of in-flight HTTP requests"), metric.WithUnit("{request}"))
	if err != nil {
		return nil, fmt.Errorf("build http.server.active_requests counter: %w", err)
	}

	repo := repotrip.New(pool)

	tripCache, err := cache.New(repo, cfg.CacheShards, cfg.CacheMaxEntries, cfg.CacheTTL, time.Now, meter)
	if err != nil {
		return nil, fmt.Errorf("build cache: %w", err)
	}

	txManager := cache.WrapTransactions(transaction.New(pool, cfg.DatabaseQueryTimeout), tripCache)
	retryPolicy := resilience.Backoff{Attempts: cfg.PushRetryMaxAttempts, Initial: cfg.PushBackoffInitial, Max: cfg.PushBackoffMax, Multiplier: cfg.PushBackoffMultiplier, Jitter: cfg.PushBackoffJitter}

	createUsecase := createuc.New(repo, txManager)
	getUsecase := getuc.New(tripCache, cfg.DatabaseQueryTimeout)
	hub := positionstream.New(32)

	var (
		finishUsecase grpcserver.Finisher = positionstream.WrapFinisher(finishuc.New(repo, txManager), hub)
		bus           *kafka.Bus
	)

	if cfg.BrokerBrokers != "" {
		var brokers []string

		for _, b := range strings.Split(cfg.BrokerBrokers, ",") {
			if b = strings.TrimSpace(b); b != "" {
				brokers = append(brokers, b)
			}
		}

		if len(brokers) == 0 {
			return nil, fmt.Errorf("BROKER_BROKERS is empty")
		}

		bus, err = kafka.New(brokers, cfg.TripEventsTopic, cfg.TripCommandsTopic, cfg.TripCommandsDLQTopic, cfg.ConsumerGroup, logger, meter, cfg.KafkaPublishTimeout)
		if err != nil {
			return nil, fmt.Errorf("build kafka: %w", err)
		}

		bus.SetRetry(retryPolicy)
		finishUsecase = finishnotify.New(finishUsecase, bus)
	}

	create := createhttp.New(createUsecase, tripMetrics, logger)
	get := gethttp.New(getUsecase)
	finish := finishhttp.New(finishUsecase, tripMetrics, logger)

	var pushClient interface {
		positions.Gateway
		Close()
	}
	if cfg.PushGRPCAddr != "" {
		pushClient, err = push.NewGRPC(cfg.PushGRPCAddr, cfg.PushRequestTimeout, logger, meter)
		if err != nil {
			return nil, fmt.Errorf("build grpc push client: %w", err)
		}
	} else {
		pushClient = push.New(cfg.PushHTTPURL, cfg.PushRequestTimeout)
	}

	protectedPush, err := push.NewResilient(ctx, pushClient, push.Policy{
		Backoff: retryPolicy, RPS: cfg.PushRateLimitRPS, Burst: cfg.PushRateLimitBurst,
		BreakerFailures: cfg.PushBreakerFailures, BreakerSuccesses: cfg.PushBreakerSuccesses,
		BreakerPause: cfg.PushBreakerPause, Budget: cfg.PushTaskTimeout,
	}, meter)
	if err != nil {
		return nil, fmt.Errorf("build push policies: %w", err)
	}

	worker, err := positions.New(pool, protectedPush, logger, meter, otelProviders.TracerProvider.Tracer(meterName), cfg.PositionCheckInterval, cfg.PositionStaleAfter, cfg.PushTaskTimeout, cfg.DatabaseQueryTimeout, cfg.PositionScanBatchSize, cfg.PositionQueueSize, cfg.PositionWorkers)
	if err != nil {
		return nil, fmt.Errorf("build position worker: %w", err)
	}

	positionService, err := positionuc.New(positionrepo.New(pool), txManager, worker, cfg.DatabaseQueryTimeout, meter)
	if err != nil {
		return nil, fmt.Errorf("build position handler: %w", err)
	}

	positionService.SetNotifier(hub)
	positionHandler := positionhttp.NewWithService(positionService, logger)

	interceptor, err := grpcserver.Interceptor(logger, meter)
	if err != nil {
		return nil, fmt.Errorf("build grpc interceptor: %w", err)
	}

	grpcServer := grpc.NewServer(grpc.StatsHandler(otelgrpc.NewServerHandler(otelgrpc.WithTracerProvider(otelProviders.TracerProvider), otelgrpc.WithMeterProvider(otelProviders.MeterProvider))), grpc.UnaryInterceptor(interceptor))
	trippb.RegisterTripServiceServer(grpcServer, grpcserver.New(createUsecase, getUsecase, finishUsecase, positionService, hub))

	healthServer := health.NewServer()
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(grpcServer, healthServer)
	reflection.Register(grpcServer)

	if bus != nil {
		bus.Start(tripcommands.New(pool, txManager, createUsecase))
	}

	cacheCtx, stopCache := context.WithCancel(context.WithoutCancel(ctx))

	cacheDone := make(chan struct{})
	go func() { defer close(cacheDone); tripCache.Run(cacheCtx) }()

	worker.Start(context.WithoutCancel(ctx))

	apiHandler := router.New(create, get, finish, pool, cfg.DatabaseQueryTimeout)
	apiHandler.Positions = positionHandler
	mux := api.HandlerWithOptions(apiHandler, api.ChiServerOptions{
		ErrorHandlerFunc: router.ErrorHandler,
		Middlewares:      []api.MiddlewareFunc{middleware.Route(activeRequests)},
	})

	handler := middleware.Recover(logger)(
		otelhttp.NewMiddleware(meterName,
			otelhttp.WithTracerProvider(otelProviders.TracerProvider),
			otelhttp.WithMeterProvider(otelProviders.MeterProvider),
		)(
			middleware.Logging(logger)(middleware.Recover(logger)(mux)),
		),
	)

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadTimeout:       cfg.HTTPReadTimeout,
		ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}

	return &Container{
		Logger:      logger,
		Server:      server,
		GRPC:        grpcServer,
		StopStreams: hub.Close,
		Close: func(ctx context.Context) error {
			hub.Close()

			stopCache()
			<-cacheDone

			workerErr := worker.Stop(ctx)

			var busErr error
			if bus != nil {
				busErr = bus.Close(ctx)
			}

			pushClient.Close()
			pool.Close()

			return errors.Join(workerErr, busErr, otelProviders.Shutdown(ctx))
		},
	}, nil
}
