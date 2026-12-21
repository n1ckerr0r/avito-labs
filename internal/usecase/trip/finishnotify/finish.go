// Package finishnotify publishes a completion only after the finish transaction commits.
package finishnotify

import (
	"context"

	"github.com/google/uuid"

	"github.com/n1ckerr0r/avito-labs/internal/model"
)

type Finisher interface {
	Execute(context.Context, uuid.UUID) (model.Trip, error)
}
type Publisher interface {
	PublishCompleted(context.Context, model.Trip)
}
type Usecase struct {
	finish    Finisher
	publisher Publisher
}

func New(f Finisher, p Publisher) *Usecase {
	return &Usecase{f, p}
}

func (u *Usecase) Execute(ctx context.Context, id uuid.UUID) (model.Trip, error) {
	t, err := u.finish.Execute(ctx, id)
	if err == nil {
		u.publisher.PublishCompleted(ctx, t)
	}

	return t, err
}
