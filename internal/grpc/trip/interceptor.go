package trip

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func Interceptor(logger *slog.Logger, m metric.Meter) (grpc.UnaryServerInterceptor, error) {
	duration, err := m.Float64Histogram("rpc.server.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}

	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (response any, err error) {
		start := time.Now()

		defer func() {
			if p := recover(); p != nil {
				logger.ErrorContext(ctx, "gRPC panic", "method", info.FullMethod, "panic", p)

				err = status.Error(codes.Internal, "internal error")
			}

			code := status.Code(err)
			duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("rpc.method", info.FullMethod), attribute.Int("rpc.grpc.status_code", int(code))))
			logger.InfoContext(ctx, "gRPC request", "method", info.FullMethod, "code", code.String(), "duration", time.Since(start))
		}()

		return handler(ctx, req)
	}, nil
}
