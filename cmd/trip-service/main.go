package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/n1ckerr0r/avito-labs/internal/config"
	"github.com/n1ckerr0r/avito-labs/internal/container"
)

func main() {
	if err := run(); err != nil {
		slog.Error("trip service startup failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app, err := container.New(context.Background(), cfg)
	if err != nil {
		return fmt.Errorf("build container: %w", err)
	}

	listener, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		_ = app.Close(context.Background())
		return fmt.Errorf("listen gRPC: %w", err)
	}

	type result struct {
		server string
		err    error
	}

	errCh := make(chan result, 2)
	go func() { errCh <- result{"HTTP", app.Server.ListenAndServe()} }()
	go func() { errCh <- result{"gRPC", app.GRPC.Serve(listener)} }()

	app.Logger.Info("trip service started", "address", cfg.HTTPAddr)

	var serveErr error

	select {
	case result := <-errCh:
		if result.err != nil && !errors.Is(result.err, http.ErrServerClosed) {
			serveErr = fmt.Errorf("serve %s: %w", result.server, result.err)
		}
	case <-signalCtx.Done():
		app.Logger.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	shutdownErr := app.Server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		_ = app.Server.Close()
	}

	app.StopStreams()

	grpcDone := make(chan struct{})

	go func() { app.GRPC.GracefulStop(); close(grpcDone) }()

	select {
	case <-grpcDone:
	case <-shutdownCtx.Done():
		app.GRPC.Stop()
		<-grpcDone
	}

	closeErr := app.Close(shutdownCtx)

	return errors.Join(serveErr, shutdownErr, closeErr)
}
