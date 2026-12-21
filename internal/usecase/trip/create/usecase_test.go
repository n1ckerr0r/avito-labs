package create_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	trip "github.com/n1ckerr0r/avito-labs/internal/domain/trip"
	"github.com/n1ckerr0r/avito-labs/internal/model"
	"github.com/n1ckerr0r/avito-labs/internal/usecase/trip/create"
)

func TestUsecase_Create(t *testing.T) {
	input := validInput()
	ctrl := gomock.NewController(t)
	repo := NewMocktripRepository(ctrl)
	tx := NewMocktxManager(ctrl)
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		return fn(ctx)
	})

	saved := expectCreate(t, repo, input, nil)
	repo.EXPECT().AddStatusHistory(gomock.Any(), gomock.Any(), nil, string(trip.StatusActive), "trip created", gomock.Any()).DoAndReturn(func(_ context.Context, id uuid.UUID, _ *string, _, _ string, at time.Time) error {
		assert.Equal(t, saved.ID, id)
		assert.Equal(t, saved.StartedAt, at)

		return nil
	})
	result, err := create.New(repo, tx).Execute(context.Background(), input)
	require.NoError(t, err)
	assert.Equal(t, true, result.Created)
	assert.Equal(t, *saved, result.Trip)
}

func TestUsecase_CreateWithKey(t *testing.T) {
	key := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	hash := []byte("request-hash")
	input := validInput()
	ctrl := gomock.NewController(t)
	repo := NewMocktripRepository(ctrl)
	tx := NewMocktxManager(ctrl)
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		return fn(ctx)
	})

	input.IdempotencyKey, input.RequestHash = &key, hash
	repo.EXPECT().ClaimIdempotencyKey(gomock.Any(), key, hash).Return(true, hash, uuid.Nil, nil)

	saved := expectCreate(t, repo, input, nil)
	repo.EXPECT().AddStatusHistory(gomock.Any(), gomock.Any(), nil, string(trip.StatusActive), "trip created", gomock.Any()).DoAndReturn(func(_ context.Context, id uuid.UUID, _ *string, _, _ string, at time.Time) error {
		assert.Equal(t, saved.ID, id)
		assert.Equal(t, saved.StartedAt, at)

		return nil
	})
	repo.EXPECT().CompleteIdempotencyKey(gomock.Any(), key, gomock.Any()).DoAndReturn(func(_ context.Context, _, id uuid.UUID) error { assert.Equal(t, saved.ID, id); return nil })
	result, err := create.New(repo, tx).Execute(context.Background(), input)
	require.NoError(t, err)
	assert.Equal(t, true, result.Created)
	assert.Equal(t, *saved, result.Trip)
}

func TestUsecase_Replay(t *testing.T) {
	key := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	existing := model.Trip{ID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), Status: string(trip.StatusActive)}
	hash := []byte("request-hash")
	input := validInput()
	ctrl := gomock.NewController(t)
	repo := NewMocktripRepository(ctrl)
	tx := NewMocktxManager(ctrl)
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		return fn(ctx)
	})

	input.IdempotencyKey, input.RequestHash = &key, hash
	repo.EXPECT().ClaimIdempotencyKey(gomock.Any(), key, hash).Return(false, hash, existing.ID, nil)
	repo.EXPECT().Get(gomock.Any(), existing.ID).Return(existing, nil)
	result, err := create.New(repo, tx).Execute(context.Background(), input)
	require.NoError(t, err)
	assert.Equal(t, false, result.Created)
	assert.Equal(t, existing, result.Trip)
}

func TestUsecase_Conflict(t *testing.T) {
	key := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	existing := model.Trip{ID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), Status: string(trip.StatusActive)}
	hash := []byte("request-hash")
	input := validInput()
	ctrl := gomock.NewController(t)
	repo := NewMocktripRepository(ctrl)
	tx := NewMocktxManager(ctrl)
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		return fn(ctx)
	})

	input.IdempotencyKey, input.RequestHash = &key, hash
	repo.EXPECT().ClaimIdempotencyKey(gomock.Any(), key, hash).Return(false, []byte("different-hash"), existing.ID, nil)
	result, err := create.New(repo, tx).Execute(context.Background(), input)
	require.ErrorIs(t, err, trip.ErrIdempotencyConflict)
	assert.Equal(t, create.Result{}, result)
}

func TestUsecase_Busy(t *testing.T) {
	input := validInput()
	ctrl := gomock.NewController(t)
	repo := NewMocktripRepository(ctrl)
	tx := NewMocktxManager(ctrl)
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		return fn(ctx)
	})

	saved := expectCreate(t, repo, input, trip.ErrDriverBusy)

	_ = saved
	result, err := create.New(repo, tx).Execute(context.Background(), input)
	require.ErrorIs(t, err, trip.ErrDriverBusy)
	assert.Equal(t, create.Result{}, result)
}

func TestUsecase_RepositoryError(t *testing.T) {
	writeErr := errors.New("write conflict")
	input := validInput()
	ctrl := gomock.NewController(t)
	repo := NewMocktripRepository(ctrl)
	tx := NewMocktxManager(ctrl)
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		return fn(ctx)
	})

	saved := expectCreate(t, repo, input, writeErr)

	_ = saved
	result, err := create.New(repo, tx).Execute(context.Background(), input)
	require.ErrorIs(t, err, writeErr)
	assert.Equal(t, create.Result{}, result)
}

func TestUsecase_CompleteError(t *testing.T) {
	key := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	hash := []byte("request-hash")
	writeErr := errors.New("write conflict")
	input := validInput()
	ctrl := gomock.NewController(t)
	repo := NewMocktripRepository(ctrl)
	tx := NewMocktxManager(ctrl)
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		return fn(ctx)
	})

	input.IdempotencyKey, input.RequestHash = &key, hash
	repo.EXPECT().ClaimIdempotencyKey(gomock.Any(), key, hash).Return(true, hash, uuid.Nil, nil)

	saved := expectCreate(t, repo, input, nil)
	repo.EXPECT().AddStatusHistory(gomock.Any(), gomock.Any(), nil, string(trip.StatusActive), "trip created", gomock.Any()).DoAndReturn(func(_ context.Context, id uuid.UUID, _ *string, _, _ string, at time.Time) error {
		assert.Equal(t, saved.ID, id)
		assert.Equal(t, saved.StartedAt, at)

		return nil
	})
	repo.EXPECT().CompleteIdempotencyKey(gomock.Any(), key, gomock.Any()).DoAndReturn(func(_ context.Context, _, id uuid.UUID) error { assert.Equal(t, saved.ID, id); return writeErr })
	result, err := create.New(repo, tx).Execute(context.Background(), input)
	require.ErrorIs(t, err, writeErr)
	assert.Equal(t, create.Result{}, result)
}

func TestUsecase_CommitError(t *testing.T) {
	commitErr := errors.New("commit failed")
	input := validInput()
	ctrl := gomock.NewController(t)
	repo := NewMocktripRepository(ctrl)
	tx := NewMocktxManager(ctrl)
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		require.NoError(t, fn(ctx))
		return commitErr
	})

	saved := expectCreate(t, repo, input, nil)
	repo.EXPECT().AddStatusHistory(gomock.Any(), gomock.Any(), nil, string(trip.StatusActive), "trip created", gomock.Any()).DoAndReturn(func(_ context.Context, id uuid.UUID, _ *string, _, _ string, at time.Time) error {
		assert.Equal(t, saved.ID, id)
		assert.Equal(t, saved.StartedAt, at)

		return nil
	})
	result, err := create.New(repo, tx).Execute(context.Background(), input)
	require.ErrorIs(t, err, commitErr)
	assert.Equal(t, create.Result{}, result)
}

func validInput() create.Input {
	return create.Input{
		UserID:     uuid.MustParse("33333333-3333-3333-3333-333333333333"),
		DriverID:   uuid.MustParse("44444444-4444-4444-4444-444444444444"),
		StartPoint: trip.Coordinates{Latitude: 55.7, Longitude: 37.6},
		EndPoint:   trip.Coordinates{Latitude: 55.8, Longitude: 37.7},
		Price:      500,
	}
}

func expectCreate(t *testing.T, repo *MocktripRepository, input create.Input, createErr error) *model.Trip {
	t.Helper()

	saved := new(model.Trip)

	repo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, got model.Trip) error {
		*saved = got
		assert.NotEqual(t, uuid.Nil, got.ID)
		assert.Equal(t, input.UserID, got.UserID)
		assert.Equal(t, input.DriverID, got.DriverID)
		assert.Equal(t, model.Coordinates(input.StartPoint), got.StartPoint)
		assert.Equal(t, model.Coordinates(input.EndPoint), got.EndPoint)
		assert.Equal(t, input.Price, got.Price)
		assert.Equal(t, string(trip.StatusActive), got.Status)
		assert.False(t, got.StartedAt.IsZero())
		assert.Nil(t, got.FinishedAt)

		return createErr
	})

	return saved
}
