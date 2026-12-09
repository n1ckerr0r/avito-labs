package trip

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/n1ckerr0r/avito-labs/internal/generated/trip/v1"
	"github.com/n1ckerr0r/avito-labs/internal/model"
	"github.com/n1ckerr0r/avito-labs/internal/positionstream"
	positions "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/positions"
)

type streamGetter struct{ ready chan struct{} }

func (g streamGetter) Execute(_ context.Context, id uuid.UUID) (model.Trip, error) {
	g.ready <- struct{}{}
	return model.Trip{ID: id, Status: "active"}, nil
}

func TestWatchBroadcastFinishAndCancellation(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	hub := positionstream.New(4)
	getter := streamGetter{ready: make(chan struct{}, 3)}

	pb.RegisterTripServiceServer(server, New(nil, getter, nil, nil, hub))
	go func() { _ = server.Serve(listener) }()

	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)

	defer func() { _ = conn.Close(); server.Stop(); _ = listener.Close() }()

	client := pb.NewTripServiceClient(conn)
	id := uuid.New()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	a, err := client.WatchTripPositions(ctx, &pb.WatchTripPositionsRequest{TripId: id.String()})
	require.NoError(t, err)
	b, err := client.WatchTripPositions(ctx, &pb.WatchTripPositionsRequest{TripId: id.String()})
	require.NoError(t, err)
	<-getter.ready
	<-getter.ready
	hub.Publish(positions.Position{TripID: id, ID: 42, RecordedAt: time.Now()})

	pa, err := a.Recv()
	require.NoError(t, err)
	require.Equal(t, int64(42), pa.Id)

	pbp, err := b.Recv()
	require.NoError(t, err)
	require.Equal(t, int64(42), pbp.Id)
	hub.Finish(id)

	_, err = a.Recv()
	require.ErrorIs(t, err, io.EOF)
	_, err = b.Recv()
	require.ErrorIs(t, err, io.EOF)

	child, cancelChild := context.WithCancel(ctx)
	c, err := client.WatchTripPositions(child, &pb.WatchTripPositionsRequest{TripId: id.String()})
	require.NoError(t, err)
	<-getter.ready
	cancelChild()

	_, err = c.Recv()
	require.Error(t, err)
}

type blockedStream struct {
	ctx     context.Context
	ready   chan struct{}
	sending chan struct{}
	exited  chan struct{}
}

func (s *blockedStream) SetHeader(metadata.MD) error  { return nil }
func (s *blockedStream) SendHeader(metadata.MD) error { close(s.ready); return nil }
func (s *blockedStream) SetTrailer(metadata.MD)       {}
func (s *blockedStream) Context() context.Context     { return s.ctx }
func (s *blockedStream) SendMsg(any) error            { return nil }
func (s *blockedStream) RecvMsg(any) error            { return nil }
func (s *blockedStream) Send(*pb.Position) error {
	close(s.sending)
	<-s.ctx.Done()
	close(s.exited)

	return s.ctx.Err()
}

func TestWatchDisconnectsSlowClient(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := positionstream.New(1)
	getter := streamGetter{ready: make(chan struct{}, 1)}
	server := New(nil, getter, nil, nil, hub)
	stream := &blockedStream{ctx: ctx, ready: make(chan struct{}), sending: make(chan struct{}), exited: make(chan struct{})}
	id := uuid.New()

	result := make(chan error, 1)
	go func() {
		result <- server.WatchTripPositions(&pb.WatchTripPositionsRequest{TripId: id.String()}, stream)
	}()

	<-stream.ready
	hub.Publish(positions.Position{TripID: id, ID: 1})
	<-stream.sending
	hub.Publish(positions.Position{TripID: id, ID: 2})
	hub.Publish(positions.Position{TripID: id, ID: 3})
	require.Equal(t, codes.ResourceExhausted, status.Code(<-result))
	cancel()
	<-stream.exited
}
