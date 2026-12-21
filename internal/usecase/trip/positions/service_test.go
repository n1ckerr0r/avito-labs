package positions

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/n1ckerr0r/avito-labs/internal/model"
)

type fakeRepo struct {
	saved  int
	err    error
	values []Position
}

func (r *fakeRepo) Save(_ context.Context, p Position) (Position, error) {
	r.saved++
	p.ID = 10

	return p, r.err
}

func (r *fakeRepo) List(_ context.Context, _ uuid.UUID, _, _ *time.Time, _ int) ([]Position, error) {
	return r.values, r.err
}

type fakeTx struct{}

func (fakeTx) Do(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type fakeCancel struct{ calls int }

func (c *fakeCancel) Cancel(context.Context, uuid.UUID) {
	c.calls++
}

func TestAdd(t *testing.T) {
	r := &fakeRepo{}
	c := &fakeCancel{}
	s, err := New(r, fakeTx{}, c, time.Second, noop.NewMeterProvider().Meter("test"))
	require.NoError(t, err)

	valid := Position{TripID: uuid.New(), Coordinates: model.Coordinates{Latitude: 1, Longitude: 2}, RecordedAt: time.Now()}
	p, err := s.Add(context.Background(), valid)
	require.NoError(t, err)
	require.Equal(t, int64(10), p.ID)
	require.Equal(t, 1, c.calls)

	for _, p := range []Position{{}, {TripID: valid.TripID, RecordedAt: valid.RecordedAt, Coordinates: model.Coordinates{Latitude: math.NaN()}}, {TripID: valid.TripID, RecordedAt: valid.RecordedAt, Coordinates: model.Coordinates{Longitude: 181}}, {TripID: valid.TripID, RecordedAt: time.Now().Add(time.Hour)}} {
		_, err = s.Add(context.Background(), p)
		require.Error(t, err)
	}

	require.Equal(t, 1, r.saved)
	r.err = errors.New("write failed")
	_, err = s.Add(context.Background(), valid)
	require.Error(t, err)
	require.Equal(t, 1, c.calls)
}

func TestList(t *testing.T) {
	r := &fakeRepo{values: []Position{{ID: 1}}}
	s, err := New(r, fakeTx{}, &fakeCancel{}, time.Second, noop.NewMeterProvider().Meter("test"))
	require.NoError(t, err)

	id := uuid.New()
	ps, err := s.List(context.Background(), id, nil, nil, 2)
	require.NoError(t, err)
	require.Len(t, ps, 1)

	_, err = s.List(context.Background(), id, nil, nil, -1)
	require.Error(t, err)

	a, b := time.Now(), time.Now().Add(-time.Hour)
	_, err = s.List(context.Background(), id, &a, &b, 0)
	require.Error(t, err)
}
