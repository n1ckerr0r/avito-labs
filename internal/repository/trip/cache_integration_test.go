//go:build integration

package trip_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/n1ckerr0r/avito-labs/internal/consumer/tripcommands"
	"github.com/n1ckerr0r/avito-labs/internal/infra/cache"
	"github.com/n1ckerr0r/avito-labs/internal/infra/postgres"
	"github.com/n1ckerr0r/avito-labs/internal/infra/postgres/transaction"
	"github.com/n1ckerr0r/avito-labs/internal/model"
	positionrepo "github.com/n1ckerr0r/avito-labs/internal/repository/positions"
	"github.com/n1ckerr0r/avito-labs/internal/repository/trip"
	"github.com/n1ckerr0r/avito-labs/internal/usecase/trip/create"
	"github.com/n1ckerr0r/avito-labs/internal/usecase/trip/finish"
	positionuc "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/positions"
)

func TestCacheInvalidatesOnlyAfterCommit(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	repo := trip.New(pool)
	c, err := cache.New(repo, 4, 100, time.Hour, time.Now, noop.NewMeterProvider().Meter("test"))
	require.NoError(t, err)

	tx := cache.WrapTransactions(transaction.New(pool, time.Second), c)
	tr := newTrip(uuid.New())
	cleanupTrip(t, pool, tr.ID)
	require.NoError(t, repo.Create(ctx, tr))
	_, err = c.Get(ctx, tr.ID)
	require.NoError(t, err)
	err = tx.Do(ctx, func(ctx context.Context) error {
		_, e := postgres.Executor(ctx, pool).Exec(ctx, "UPDATE trips SET price=999 WHERE id=$1", tr.ID)
		require.NoError(t, e)

		return assert.AnError
	})
	require.ErrorIs(t, err, assert.AnError)
	got, err := c.Get(ctx, tr.ID)
	require.NoError(t, err)
	assert.Equal(t, tr.Price, got.Price)
	_, err = finish.New(repo, tx).Execute(ctx, tr.ID)
	require.NoError(t, err)
	got, err = c.Get(ctx, tr.ID)
	require.NoError(t, err)
	assert.Equal(t, "completed", got.Status)
}

func TestCacheNestedCommandCommit(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	repo := trip.New(pool)
	c, err := cache.New(repo, 4, 100, time.Hour, time.Now, noop.NewMeterProvider().Meter("test"))
	require.NoError(t, err)

	tx := cache.WrapTransactions(transaction.New(pool, time.Second), c)
	handler := tripcommands.New(pool, tx, create.New(repo, tx))
	commandID, user, driver := uuid.New(), uuid.New(), uuid.New()
	body := []byte(`{"command_id":"` + commandID.String() + `","user_id":"` + user.String() + `","driver_id":"` + driver.String() + `","start_point":{"latitude":1,"longitude":2},"end_point":{"latitude":2,"longitude":3},"price":100,"issued_at":"` + time.Now().UTC().Format(time.RFC3339) + `"}`)
	duplicate, err := handler.Handle(ctx, body)
	require.NoError(t, err)
	assert.False(t, duplicate)

	var id uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, "SELECT trip_id FROM processed_commands WHERE command_id=$1", commandID).Scan(&id))
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DELETE FROM processed_commands WHERE command_id=$1", commandID) })
	cleanupTrip(t, pool, id)
	got, err := c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, user, got.UserID)
	// A nested transaction must not clear the cache until its outer commit.
	require.NoError(t, tx.Do(ctx, func(ctx context.Context) error {
		require.NoError(t, tx.Do(ctx, func(ctx context.Context) error {
			_, e := postgres.Executor(ctx, pool).Exec(ctx, "UPDATE trips SET price=200 WHERE id=$1", id)
			return e
		}))
		old, e := c.Get(context.WithoutCancel(ctx), id)
		require.NoError(t, e)
		assert.Equal(t, int64(100), old.Price)

		return nil
	}))
	got, err = c.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, int64(200), got.Price)
}

type cacheCanceller struct{}

func (cacheCanceller) Cancel(context.Context, uuid.UUID) {
}

func TestCacheInvalidatesOnPosition(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	repo := trip.New(pool)
	meter := noop.NewMeterProvider().Meter("test")
	c, err := cache.New(repo, 4, 100, time.Hour, time.Now, meter)
	require.NoError(t, err)

	tx := cache.WrapTransactions(transaction.New(pool, time.Second), c)
	tr := newTrip(uuid.New())
	cleanupTrip(t, pool, tr.ID)
	require.NoError(t, repo.Create(ctx, tr))
	got, err := c.Get(ctx, tr.ID)
	require.NoError(t, err)
	require.Nil(t, got.LastPositionAt)

	service, err := positionuc.New(positionrepo.New(pool), tx, cacheCanceller{}, time.Second, meter)
	require.NoError(t, err)

	at := time.Now().UTC().Truncate(time.Microsecond)
	_, err = service.Add(ctx, positionuc.Position{TripID: tr.ID, Coordinates: model.Coordinates{Latitude: 1, Longitude: 2}, RecordedAt: at})
	require.NoError(t, err)
	got, err = c.Get(ctx, tr.ID)
	require.NoError(t, err)
	require.NotNil(t, got.LastPositionAt)
	assert.True(t, at.Equal(*got.LastPositionAt))
}
