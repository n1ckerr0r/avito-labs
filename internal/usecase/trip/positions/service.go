// Package positions manages trip coordinates for both transports.
package positions

import (
	"context"
	"math"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"

	trip "github.com/n1ckerr0r/avito-labs/internal/domain/trip"
	"github.com/n1ckerr0r/avito-labs/internal/model"
)

type Position struct {
	ID          int64
	TripID      uuid.UUID
	Coordinates model.Coordinates
	RecordedAt  time.Time
}
type repository interface {
	Save(context.Context, Position) (Position, error)
	List(context.Context, uuid.UUID, *time.Time, *time.Time, int) ([]Position, error)
}
type txManager interface {
	Do(context.Context, func(context.Context) error) error
}
type canceller interface {
	Cancel(context.Context, uuid.UUID)
}
type Service struct {
	repo     repository
	tx       txManager
	cancel   canceller
	timeout  time.Duration
	saved    metric.Int64Counter
	notifier interface{ Publish(Position) }
}

func New(repo repository, tx txManager, c canceller, timeout time.Duration, meter metric.Meter) (*Service, error) {
	counter, err := meter.Int64Counter("tripgo.positions.saved")
	if err != nil {
		return nil, err
	}

	return &Service{repo: repo, tx: tx, cancel: c, timeout: timeout, saved: counter}, nil
}

// SetNotifier is configured during startup before requests are served.
func (s *Service) SetNotifier(n interface{ Publish(Position) }) {
	s.notifier = n
}

func (s *Service) Add(ctx context.Context, p Position) (Position, error) {
	lat, lon := p.Coordinates.Latitude, p.Coordinates.Longitude
	if p.TripID == uuid.Nil || p.RecordedAt.IsZero() || p.RecordedAt.After(time.Now().Add(time.Minute)) || math.IsNaN(lat) || math.IsNaN(lon) || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return Position{}, &trip.ValidationError{Field: "position", Reason: "invalid coordinates or recorded_at"}
	}

	err := s.tx.Do(ctx, func(ctx context.Context) error { var err error; p, err = s.repo.Save(ctx, p); return err })
	if err != nil {
		return Position{}, err
	}

	s.cancel.Cancel(ctx, p.TripID)
	s.saved.Add(ctx, 1)

	if s.notifier != nil {
		s.notifier.Publish(p)
	}

	return p, nil
}

func (s *Service) List(ctx context.Context, id uuid.UUID, from, to *time.Time, limit int) ([]Position, error) {
	if id == uuid.Nil || limit < 0 || (from != nil && to != nil && from.After(*to)) {
		return nil, &trip.ValidationError{Field: "filter", Reason: "invalid trip ID, time range or limit"}
	}

	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	return s.repo.List(ctx, id, from, to, limit)
}
