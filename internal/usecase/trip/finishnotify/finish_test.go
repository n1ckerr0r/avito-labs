package finishnotify

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/n1ckerr0r/avito-labs/internal/model"
)

type finisher struct{ err error }

func (f finisher) Execute(_ context.Context, id uuid.UUID) (model.Trip, error) {
	return model.Trip{ID: id}, f.err
}

type publisher struct{ calls int }

func (p *publisher) PublishCompleted(context.Context, model.Trip) {
	p.calls++
}

func TestPublishOnlyAfterSuccess(t *testing.T) {
	p := &publisher{}
	id := uuid.New()
	got, err := New(finisher{}, p).Execute(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, id, got.ID)
	require.Equal(t, 1, p.calls)
	_, err = New(finisher{err: errors.New("failed")}, p).Execute(context.Background(), id)
	require.Error(t, err)
	require.Equal(t, 1, p.calls)
}
