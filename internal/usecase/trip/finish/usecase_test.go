package finish_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	trip "github.com/n1ckerr0r/avito-labs/internal/domain/trip"
	"github.com/n1ckerr0r/avito-labs/internal/model"
	"github.com/n1ckerr0r/avito-labs/internal/usecase/trip/finish"
)

type fixture struct {
	repo   *MocktripRepository
	uc     *finish.Usecase
	active model.Trip
}

func newFixture(t *testing.T) fixture {
	ctrl := gomock.NewController(t)
	repo, tx := NewMocktripRepository(ctrl), NewMocktxManager(ctrl)
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) })

	return fixture{repo: repo, uc: finish.New(repo, tx), active: model.Trip{
		ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(),
		StartPoint: model.Coordinates{Latitude: 1, Longitude: 2}, EndPoint: model.Coordinates{Latitude: 3, Longitude: 4},
		Price: 500, Status: string(trip.StatusActive), StartedAt: time.Now().UTC().Add(-time.Minute),
	}}
}

func (f fixture) expectUpdate(t *testing.T, err error) *model.Trip {
	t.Helper()

	updated := new(model.Trip)

	f.repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, got model.Trip) error {
		require.NotNil(t, got.FinishedAt)

		expected := f.active
		expected.Status = string(trip.StatusCompleted)
		expected.FinishedAt = got.FinishedAt
		assert.Equal(t, expected, got)
		assert.False(t, got.FinishedAt.Before(got.StartedAt))
		*updated = got

		return err
	})

	return updated
}

func (f fixture) expectHistory(t *testing.T, updated *model.Trip, err error) {
	t.Helper()
	f.repo.EXPECT().AddStatusHistory(gomock.Any(), f.active.ID, gomock.Any(), string(trip.StatusCompleted), "trip finished", gomock.Any()).DoAndReturn(func(_ context.Context, _ uuid.UUID, from *string, _, _ string, at time.Time) error {
		require.NotNil(t, from)
		assert.Equal(t, string(trip.StatusActive), *from)
		require.NotNil(t, updated.FinishedAt)
		assert.Equal(t, *updated.FinishedAt, at)

		return err
	})
}

func TestUsecase_Finish(t *testing.T) {
	f := newFixture(t)
	f.repo.EXPECT().GetForUpdate(gomock.Any(), f.active.ID).Return(f.active, nil)
	updated := f.expectUpdate(t, nil)
	f.expectHistory(t, updated, nil)
	got, err := f.uc.Execute(context.Background(), f.active.ID)
	require.NoError(t, err)
	assert.Equal(t, *updated, got)
}

func TestUsecase_AlreadyCompleted(t *testing.T) {
	f := newFixture(t)
	completed := f.active
	completed.Status = string(trip.StatusCompleted)
	f.repo.EXPECT().GetForUpdate(gomock.Any(), f.active.ID).Return(completed, nil)
	_, err := f.uc.Execute(context.Background(), f.active.ID)
	require.ErrorIs(t, err, trip.ErrTripCompleted)
}

func TestUsecase_NotFound(t *testing.T) {
	f := newFixture(t)
	f.repo.EXPECT().GetForUpdate(gomock.Any(), f.active.ID).Return(model.Trip{}, trip.ErrTripNotFound)
	_, err := f.uc.Execute(context.Background(), f.active.ID)
	require.ErrorIs(t, err, trip.ErrTripNotFound)
}

func TestUsecase_UpdateError(t *testing.T) {
	f := newFixture(t)
	f.repo.EXPECT().GetForUpdate(gomock.Any(), f.active.ID).Return(f.active, nil)
	f.expectUpdate(t, assert.AnError)
	_, err := f.uc.Execute(context.Background(), f.active.ID)
	require.ErrorIs(t, err, assert.AnError)
}

func TestUsecase_HistoryError(t *testing.T) {
	f := newFixture(t)
	f.repo.EXPECT().GetForUpdate(gomock.Any(), f.active.ID).Return(f.active, nil)
	updated := f.expectUpdate(t, nil)
	f.expectHistory(t, updated, assert.AnError)
	_, err := f.uc.Execute(context.Background(), f.active.ID)
	require.ErrorIs(t, err, assert.AnError)
}
