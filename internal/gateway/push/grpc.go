package push

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pushv1 "github.com/n1ckerr0r/avito-labs/internal/generated/push/v1"
)

// GRPCClient reuses a single connection for all push requests.
type GRPCClient struct {
	conn     *grpc.ClientConn
	client   pushv1.PushServiceClient
	timeout  time.Duration
	logger   *slog.Logger
	requests metric.Int64Counter
	duration metric.Float64Histogram
}

func NewGRPC(addr string, timeout time.Duration, logger *slog.Logger, meter metric.Meter) (*GRPCClient, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithStatsHandler(otelgrpc.NewClientHandler()))
	if err != nil {
		return nil, fmt.Errorf("create push connection: %w", err)
	}

	counter, err := meter.Int64Counter("tripgo.push.grpc.requests")
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	duration, err := meter.Float64Histogram("rpc.client.duration", metric.WithUnit("s"))
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	return &GRPCClient{conn: conn, client: pushv1.NewPushServiceClient(conn), timeout: timeout, logger: logger, requests: counter, duration: duration}, nil
}

func (c *GRPCClient) Request(ctx context.Context, trip, driver uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	start := time.Now()
	_, err := c.client.SendPush(ctx, &pushv1.SendPushRequest{RequestId: uuid.NewString(), RecipientId: driver.String(), Kind: pushv1.PushKind_PUSH_KIND_REQUEST_POSITION, Data: map[string]string{"trip_id": trip.String()}})
	grpcCode := status.Code(err)
	code := grpcCode.String()
	c.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("rpc.method", "SendPush"), attribute.Int("rpc.grpc.status_code", int(grpcCode))))
	c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("grpc_code", code)))

	if err != nil {
		c.logger.WarnContext(ctx, "gRPC push failed", "grpc_code", code, "error", err)
		return fmt.Errorf("send push: %w", err)
	}

	return nil
}

func (c *GRPCClient) Close() {
	_ = c.conn.Close()
}
