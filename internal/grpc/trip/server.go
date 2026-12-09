// Package trip adapts the trip use cases to gRPC.
package trip

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/n1ckerr0r/avito-labs/internal/domain/trip"
	pb "github.com/n1ckerr0r/avito-labs/internal/generated/trip/v1"
	"github.com/n1ckerr0r/avito-labs/internal/model"
	"github.com/n1ckerr0r/avito-labs/internal/positionstream"
	create "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/create"
	positions "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/positions"
)

type Creator interface {
	Execute(context.Context, create.Input) (create.Result, error)
}
type Getter interface {
	Execute(context.Context, uuid.UUID) (model.Trip, error)
}
type Finisher interface {
	Execute(context.Context, uuid.UUID) (model.Trip, error)
}
type Positioner interface {
	Add(context.Context, positions.Position) (positions.Position, error)
	List(context.Context, uuid.UUID, *time.Time, *time.Time, int) ([]positions.Position, error)
}
type Server struct {
	pb.UnimplementedTripServiceServer
	create    Creator
	get       Getter
	finish    Finisher
	positions Positioner
	hub       *positionstream.Hub
}

func New(c Creator, g Getter, f Finisher, p Positioner, hubs ...*positionstream.Hub) *Server {
	var hub *positionstream.Hub
	if len(hubs) > 0 {
		hub = hubs[0]
	}

	return &Server{create: c, get: g, finish: f, positions: p, hub: hub}
}

func mapError(err error) error {
	if err == nil {
		return nil
	}

	var v *domain.ValidationError
	switch {
	case errors.As(err, &v):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, domain.ErrTripNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, domain.ErrTripCompleted):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, domain.ErrDriverBusy), errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrIdempotencyConflict):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error())
	default:
		return status.Error(codes.Internal, "internal error")
	}
}

func parseID(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "invalid UUID")
	}

	return id, nil
}

func timestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}

	return timestamppb.New(t)
}

func tripProto(t model.Trip) *pb.Trip {
	p := &pb.Trip{Id: t.ID.String(), UserId: t.UserID.String(), DriverId: t.DriverID.String(), StartPoint: &pb.Coordinates{Latitude: t.StartPoint.Latitude, Longitude: t.StartPoint.Longitude}, EndPoint: &pb.Coordinates{Latitude: t.EndPoint.Latitude, Longitude: t.EndPoint.Longitude}, Price: t.Price, StartedAt: timestamp(t.StartedAt)}
	switch t.Status {
	case "active":
		p.Status = pb.TripStatus_TRIP_STATUS_ACTIVE
	case "completed":
		p.Status = pb.TripStatus_TRIP_STATUS_COMPLETED
	}

	if t.FinishedAt != nil {
		p.FinishedAt = timestamp(*t.FinishedAt)
	}

	if t.LastPositionAt != nil {
		p.LastPositionAt = timestamp(*t.LastPositionAt)
	}

	return p
}

func positionProto(p positions.Position) *pb.Position {
	return &pb.Position{Id: p.ID, TripId: p.TripID.String(), Coordinates: &pb.Coordinates{Latitude: p.Coordinates.Latitude, Longitude: p.Coordinates.Longitude}, RecordedAt: timestamp(p.RecordedAt)}
}

func (s *Server) CreateTrip(ctx context.Context, r *pb.CreateTripRequest) (*pb.Trip, error) {
	if r == nil || r.StartPoint == nil || r.EndPoint == nil {
		return nil, status.Error(codes.InvalidArgument, "coordinates required")
	}

	u, e := parseID(r.UserId)
	if e != nil {
		return nil, e
	}

	d, e := parseID(r.DriverId)
	if e != nil {
		return nil, e
	}

	v, e := s.create.Execute(ctx, create.Input{UserID: u, DriverID: d, StartPoint: domain.Coordinates{Latitude: r.StartPoint.Latitude, Longitude: r.StartPoint.Longitude}, EndPoint: domain.Coordinates{Latitude: r.EndPoint.Latitude, Longitude: r.EndPoint.Longitude}, Price: r.Price})
	if e != nil {
		return nil, mapError(e)
	}

	return tripProto(v.Trip), nil
}

func (s *Server) GetTrip(ctx context.Context, r *pb.GetTripRequest) (*pb.Trip, error) {
	id, e := parseID(r.GetTripId())
	if e != nil {
		return nil, e
	}

	v, e := s.get.Execute(ctx, id)
	if e != nil {
		return nil, mapError(e)
	}

	return tripProto(v), nil
}

func (s *Server) FinishTrip(ctx context.Context, r *pb.FinishTripRequest) (*pb.Trip, error) {
	id, e := parseID(r.GetTripId())
	if e != nil {
		return nil, e
	}

	v, e := s.finish.Execute(ctx, id)
	if e != nil {
		return nil, mapError(e)
	}

	return tripProto(v), nil
}

func (s *Server) AddPosition(ctx context.Context, r *pb.AddPositionRequest) (*pb.Position, error) {
	id, e := parseID(r.GetTripId())
	if e != nil {
		return nil, e
	}

	if r.Coordinates == nil || r.RecordedAt == nil || r.RecordedAt.CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid position")
	}

	p, e := s.positions.Add(ctx, positions.Position{TripID: id, Coordinates: model.Coordinates{Latitude: r.Coordinates.Latitude, Longitude: r.Coordinates.Longitude}, RecordedAt: r.RecordedAt.AsTime()})
	if e != nil {
		return nil, mapError(e)
	}

	return positionProto(p), nil
}

func (s *Server) ListPositions(ctx context.Context, r *pb.ListPositionsRequest) (*pb.ListPositionsResponse, error) {
	id, e := parseID(r.GetTripId())
	if e != nil {
		return nil, e
	}

	var from, to *time.Time
	for _, v := range []struct {
		p      *timestamppb.Timestamp
		target **time.Time
	}{{r.From, &from}, {r.To, &to}} {
		if v.p != nil {
			if v.p.CheckValid() != nil {
				return nil, status.Error(codes.InvalidArgument, "invalid timestamp")
			}

			t := v.p.AsTime()
			*v.target = &t
		}
	}

	ps, e := s.positions.List(ctx, id, from, to, int(r.Limit))
	if e != nil {
		return nil, mapError(e)
	}

	out := &pb.ListPositionsResponse{Positions: make([]*pb.Position, 0, len(ps))}
	for _, p := range ps {
		out.Positions = append(out.Positions, positionProto(p))
	}

	return out, nil
}

// WatchTripPositions sends newly committed positions until the trip ends or the client leaves.
func (s *Server) WatchTripPositions(req *pb.WatchTripPositionsRequest, stream grpc.ServerStreamingServer[pb.Position]) error {
	id, err := parseID(req.GetTripId())
	if err != nil {
		return err
	}

	if s.hub == nil {
		return status.Error(codes.Unavailable, "streaming is unavailable")
	}

	sub, unsubscribe := s.hub.Subscribe(id)
	defer unsubscribe()

	trip, err := s.get.Execute(stream.Context(), id)
	if err != nil {
		return mapError(err)
	}

	if trip.Status != "active" {
		return nil
	}

	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return err
	}

	sendErrors := make(chan error, 1)

	go func() {
		for {
			select {
			case <-stream.Context().Done():
				return
			case <-sub.Done:
				return
			case p := <-sub.Updates:
				if e := stream.Send(positionProto(p)); e != nil {
					sendErrors <- e
					return
				}
			}
		}
	}()

	select {
	case <-stream.Context().Done():
		return status.FromContextError(stream.Context().Err()).Err()
	case err := <-sendErrors:
		return err
	case <-sub.Done:
		if errors.Is(s.hub.Err(sub), positionstream.ErrSlow) {
			return status.Error(codes.ResourceExhausted, "subscriber is too slow")
		}

		return nil
	}
}
