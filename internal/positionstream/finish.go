package positionstream

import (
	"context"

	"github.com/google/uuid"

	"github.com/n1ckerr0r/avito-labs/internal/model"
)

type Finisher interface {
	Execute(context.Context, uuid.UUID) (model.Trip, error)
}
type FinisherWithNotifications struct {
	inner Finisher
	hub   *Hub
}

func WrapFinisher(inner Finisher, hub *Hub) *FinisherWithNotifications {
	return &FinisherWithNotifications{inner, hub}
}

func (f *FinisherWithNotifications) Execute(ctx context.Context, id uuid.UUID) (model.Trip, error) {
	t, err := f.inner.Execute(ctx, id)
	if err == nil {
		f.hub.Finish(id)
	}

	return t, err
}
