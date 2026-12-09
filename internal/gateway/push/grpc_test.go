package push

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pushv1 "github.com/n1ckerr0r/avito-labs/internal/generated/push/v1"
)

type pushServer struct {
	pushv1.UnimplementedPushServiceServer
	request *pushv1.SendPushRequest
	fail    bool
}

func (s *pushServer) SendPush(_ context.Context, req *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	s.request = req
	if s.fail {
		return nil, status.Error(codes.ResourceExhausted, "busy")
	}

	return &pushv1.SendPushResponse{}, nil
}

func TestGRPCRequest(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := grpc.NewServer()
	handler := &pushServer{}

	pushv1.RegisterPushServiceServer(server, handler)
	go func() { _ = server.Serve(listener) }()

	t.Cleanup(server.Stop)

	client, err := NewGRPC(listener.Addr().String(), time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewMeterProvider().Meter("test"))
	require.NoError(t, err)
	t.Cleanup(client.Close)

	trip, driver := uuid.New(), uuid.New()
	require.NoError(t, client.Request(context.Background(), trip, driver))
	require.Equal(t, driver.String(), handler.request.RecipientId)
	require.Equal(t, trip.String(), handler.request.Data["trip_id"])
	require.Equal(t, pushv1.PushKind_PUSH_KIND_REQUEST_POSITION, handler.request.Kind)
	_, err = uuid.Parse(handler.request.RequestId)
	require.NoError(t, err)

	handler.fail = true
	err = client.Request(context.Background(), trip, driver)
	require.Equal(t, codes.ResourceExhausted, status.Code(err))
}
