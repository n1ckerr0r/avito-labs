package cache

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/n1ckerr0r/avito-labs/internal/model"
)

func newCache(t *testing.T, repo Repository, now func() time.Time, meter metric.Meter) *Cache {
	t.Helper()

	c, err := New(repo, 1, 2, time.Second, now, meter)
	require.NoError(t, err)

	return c
}

func TestHitExpiryInvalidation(t *testing.T) {
	ctx := context.Background()
	repo := NewMockRepository(gomock.NewController(t))
	now := time.Unix(0, 0)
	id := uuid.New()
	active := model.Trip{ID: id, Status: "active"}
	completed := model.Trip{ID: id, Status: "completed"}
	c := newCache(t, repo, func() time.Time { return now }, noop.NewMeterProvider().Meter("test"))
	gomock.InOrder(
		repo.EXPECT().Get(ctx, id).Return(active, nil),
		repo.EXPECT().Get(ctx, id).Return(active, nil),
		repo.EXPECT().Get(ctx, id).Return(completed, nil),
	)
	got, err := c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, active, got)
	got, err = c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, active, got)

	now = now.Add(time.Second)
	_, err = c.Get(ctx, id)
	require.NoError(t, err)
	c.Clear(ctx)
	got, err = c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, completed, got)
}

func TestLRUAndSweep(t *testing.T) {
	ctx := context.Background()
	repo := NewMockRepository(gomock.NewController(t))
	now := time.Unix(0, 0)
	c := newCache(t, repo, func() time.Time { return now }, noop.NewMeterProvider().Meter("test"))
	a, b, d := uuid.New(), uuid.New(), uuid.New()
	repo.EXPECT().Get(ctx, a).Return(model.Trip{ID: a}, nil).Times(1)
	repo.EXPECT().Get(ctx, b).Return(model.Trip{ID: b}, nil).Times(2)
	repo.EXPECT().Get(ctx, d).Return(model.Trip{ID: d}, nil).Times(1)

	for _, id := range []uuid.UUID{a, b, a, d, b} {
		_, err := c.Get(ctx, id)
		require.NoError(t, err)
	}

	now = now.Add(time.Second)

	c.Sweep(ctx)
	assert.Empty(t, c.shards[0].entries)
	assert.Zero(t, c.shards[0].lru.Len())
}

// Every miss emits a counter before waiting for the shared flight.
type countingMeter struct {
	metric.Meter
	counter metric.Int64Counter
}

func (m countingMeter) Int64Counter(name string, options ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	if name == "tripgo.cache.requests" {
		return m.counter, nil
	}

	return m.Meter.Int64Counter(name, options...)
}

type countingCounter struct {
	metric.Int64Counter
	arrived chan struct{}
}

func (c countingCounter) Add(context.Context, int64, ...metric.AddOption) {
	c.arrived <- struct{}{}
}

func TestSingleFlight100Misses(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx := context.Background()
	repo := NewMockRepository(gomock.NewController(t))
	meter := noop.NewMeterProvider().Meter("test")
	arrived := make(chan struct{}, 100)
	counter, _ := meter.Int64Counter("counter")
	c := newCache(t, repo, time.Now, countingMeter{Meter: meter, counter: countingCounter{Int64Counter: counter, arrived: arrived}})
	id := uuid.New()
	release := make(chan struct{})

	repo.EXPECT().Get(gomock.Any(), id).DoAndReturn(func(context.Context, uuid.UUID) (model.Trip, error) { <-release; return model.Trip{ID: id}, nil }).Times(1)

	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() { got, err := c.Get(ctx, id); assert.NoError(t, err); assert.Equal(t, id, got.ID) })
	}

	for range 100 {
		<-arrived
	}

	close(release)
	wg.Wait()
}

func TestInvalidationDuringLoad(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx := context.Background()
	repo := NewMockRepository(gomock.NewController(t))
	c := newCache(t, repo, time.Now, noop.NewMeterProvider().Meter("test"))
	id := uuid.New()
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})

	repo.EXPECT().Get(ctx, id).DoAndReturn(func(context.Context, uuid.UUID) (model.Trip, error) {
		close(started)
		<-release

		return model.Trip{ID: id, Status: "active"}, nil
	})

	go func() { defer close(done); _, err := c.Get(ctx, id); assert.NoError(t, err) }()

	<-started
	c.Clear(ctx)
	repo.EXPECT().Get(ctx, id).Return(model.Trip{ID: id, Status: "completed"}, nil)
	got, err := c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "completed", got.Status)
	close(release)
	<-done

	got, err = c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "completed", got.Status)
}

func TestCopiesPointerFields(t *testing.T) {
	ctx := context.Background()
	repo := NewMockRepository(gomock.NewController(t))
	c := newCache(t, repo, time.Now, noop.NewMeterProvider().Meter("test"))
	id := uuid.New()
	at := time.Now()
	repo.EXPECT().Get(ctx, id).Return(model.Trip{ID: id, FinishedAt: &at}, nil)
	got, err := c.Get(ctx, id)
	require.NoError(t, err)

	*got.FinishedAt = time.Time{}
	got, err = c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, at, *got.FinishedAt)
}

func TestCleanupStops(t *testing.T) {
	defer goleak.VerifyNone(t)

	repo := NewMockRepository(gomock.NewController(t))
	c := newCache(t, repo, time.Now, noop.NewMeterProvider().Meter("test"))
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()

	cancel()
	<-done
}

func TestWaiterCancellation(t *testing.T) {
	defer goleak.VerifyNone(t)

	repo := NewMockRepository(gomock.NewController(t))
	c := newCache(t, repo, time.Now, noop.NewMeterProvider().Meter("test"))
	id := uuid.New()
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})

	repo.EXPECT().Get(gomock.Any(), id).DoAndReturn(func(context.Context, uuid.UUID) (model.Trip, error) {
		close(started)
		<-release

		return model.Trip{ID: id}, nil
	})

	go func() { defer close(done); _, err := c.Get(context.Background(), id); assert.NoError(t, err) }()

	<-started

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := c.Get(ctx, id)
	require.ErrorIs(t, err, context.Canceled)
	close(release)
	<-done
}

func TestErrorsAreNotCached(t *testing.T) {
	ctx := context.Background()
	repo := NewMockRepository(gomock.NewController(t))
	c := newCache(t, repo, time.Now, noop.NewMeterProvider().Meter("test"))
	id := uuid.New()
	gomock.InOrder(repo.EXPECT().Get(ctx, id).Return(model.Trip{}, assert.AnError), repo.EXPECT().Get(ctx, id).Return(model.Trip{ID: id}, nil))
	_, err := c.Get(ctx, id)
	require.ErrorIs(t, err, assert.AnError)
	got, err := c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, id, got.ID)
}
