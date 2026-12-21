package trip

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/n1ckerr0r/avito-labs/internal/domain/trip"
	pb "github.com/n1ckerr0r/avito-labs/internal/generated/trip/v1"
	"github.com/n1ckerr0r/avito-labs/internal/model"
	create "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/create"
	positions "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/positions"
)

type fake struct {
	trip model.Trip
	err  error
	pos  positions.Position
}

func (f *fake) Execute(_ context.Context, _ uuid.UUID) (model.Trip, error) {
	return f.trip, f.err
}

type creator struct{ f *fake }

func (c creator) Execute(_ context.Context, _ create.Input) (create.Result, error) {
	return create.Result{Trip: c.f.trip}, c.f.err
}

func (f *fake) Add(_ context.Context, p positions.Position) (positions.Position, error) {
	f.pos = p
	p.ID = 5

	return p, f.err
}

func (f *fake) List(_ context.Context, _ uuid.UUID, _, _ *time.Time, _ int) ([]positions.Position, error) {
	return []positions.Position{f.pos}, f.err
}

func TestMethods(t *testing.T) {
	id := uuid.New()
	now := time.Now().UTC()
	f := &fake{trip: model.Trip{ID: id, UserID: uuid.New(), DriverID: uuid.New(), Status: "active", StartedAt: now}}
	s := New(creator{f}, f, f, f)
	ctx := context.Background()
	created, err := s.CreateTrip(ctx, &pb.CreateTripRequest{UserId: f.trip.UserID.String(), DriverId: f.trip.DriverID.String(), StartPoint: &pb.Coordinates{}, EndPoint: &pb.Coordinates{}})
	require.NoError(t, err)
	require.Equal(t, id.String(), created.Id)
	got, err := s.GetTrip(ctx, &pb.GetTripRequest{TripId: id.String()})
	require.NoError(t, err)
	require.Equal(t, pb.TripStatus_TRIP_STATUS_ACTIVE, got.Status)

	finished, err := s.FinishTrip(ctx, &pb.FinishTripRequest{TripId: id.String()})
	require.NoError(t, err)
	require.Equal(t, id.String(), finished.Id)
	p, err := s.AddPosition(ctx, &pb.AddPositionRequest{TripId: id.String(), Coordinates: &pb.Coordinates{Latitude: 1}, RecordedAt: timestamppb.New(now)})
	require.NoError(t, err)
	require.Equal(t, int64(5), p.Id)

	list, err := s.ListPositions(ctx, &pb.ListPositionsRequest{TripId: id.String()})
	require.NoError(t, err)
	require.Len(t, list.Positions, 1)

	_, err = s.GetTrip(ctx, &pb.GetTripRequest{TripId: "bad"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = s.AddPosition(ctx, &pb.AddPositionRequest{TripId: id.String()})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = s.CreateTrip(ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{{&domain.ValidationError{Field: "price"}, codes.InvalidArgument}, {domain.ErrTripNotFound, codes.NotFound}, {domain.ErrTripCompleted, codes.FailedPrecondition}, {domain.ErrDriverBusy, codes.AlreadyExists}, {errors.New("private"), codes.Internal}} {
		require.Equal(t, tc.code, status.Code(mapError(tc.err)))
	}
}

func TestConversionZeroTimes(t *testing.T) {
	p := tripProto(model.Trip{})
	require.Nil(t, p.StartedAt)
	require.Nil(t, p.FinishedAt)
	require.Nil(t, p.LastPositionAt)
	require.Equal(t, pb.TripStatus_TRIP_STATUS_UNSPECIFIED, p.Status)
}

func TestEachMethodMapsDomainErrors(t *testing.T) {
	id := uuid.New().String()
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{
		{&domain.ValidationError{Field: "field"}, codes.InvalidArgument},
		{domain.ErrTripNotFound, codes.NotFound},
		{domain.ErrTripCompleted, codes.FailedPrecondition},
		{domain.ErrDriverBusy, codes.AlreadyExists},
		{errors.New("private"), codes.Internal},
	} {
		f := &fake{err: tc.err}
		s := New(creator{f}, f, f, f)
		ctx := context.Background()

		calls := []func() error{
			func() error {
				_, err := s.CreateTrip(ctx, &pb.CreateTripRequest{UserId: id, DriverId: id, StartPoint: &pb.Coordinates{}, EndPoint: &pb.Coordinates{}})
				return err
			},
			func() error { _, err := s.GetTrip(ctx, &pb.GetTripRequest{TripId: id}); return err },
			func() error { _, err := s.FinishTrip(ctx, &pb.FinishTripRequest{TripId: id}); return err },
			func() error {
				_, err := s.AddPosition(ctx, &pb.AddPositionRequest{TripId: id, Coordinates: &pb.Coordinates{}, RecordedAt: timestamppb.Now()})
				return err
			},
			func() error { _, err := s.ListPositions(ctx, &pb.ListPositionsRequest{TripId: id}); return err },
		}
		for _, call := range calls {
			require.Equal(t, tc.code, status.Code(call()), "error: %v", tc.err)
		}
	}
}
