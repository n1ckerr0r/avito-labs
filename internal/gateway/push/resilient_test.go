package push

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/n1ckerr0r/avito-labs/internal/infra/resilience"
)

func TestGRPCClassification(t *testing.T) {
	for _, tt := range []struct {
		code  codes.Code
		retry bool
	}{
		{codes.InvalidArgument, false},
		{codes.PermissionDenied, false},
		{codes.Unavailable, true},
		{codes.ResourceExhausted, true},
		{codes.DeadlineExceeded, true},
	} {
		t.Run(tt.code.String(), func(t *testing.T) { require.Equal(t, tt.retry, retryPush(status.Error(tt.code, "test"))) })
	}
}

func TestOpenBreakerSkipsNetwork(t *testing.T) {
	ctx := context.Background()
	gateway := NewMockGateway(gomock.NewController(t))
	gateway.EXPECT().Request(gomock.Any(), gomock.Any(), gomock.Any()).Return(status.Error(codes.Unavailable, "down")).Times(2)
	client, err := NewResilient(ctx, gateway, Policy{Backoff: resilience.Backoff{Attempts: 1}, RPS: 100, Burst: 100, BreakerFailures: 2, BreakerSuccesses: 1, BreakerPause: time.Hour, Budget: time.Second}, noop.NewMeterProvider().Meter("test"))
	require.NoError(t, err)
	require.Error(t, client.Request(ctx, uuid.New(), uuid.New()))
	require.Error(t, client.Request(ctx, uuid.New(), uuid.New()))
	require.ErrorIs(t, client.Request(ctx, uuid.New(), uuid.New()), ErrCircuitOpen)
}
