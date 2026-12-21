// Package tripcommands validates and handles commands using a transactional inbox.
package tripcommands

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	trip "github.com/n1ckerr0r/avito-labs/internal/domain/trip"
	"github.com/n1ckerr0r/avito-labs/internal/infra/postgres"
	create "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/create"
)

type transaction interface {
	Do(context.Context, func(context.Context) error) error
}
type creator interface {
	Execute(context.Context, create.Input) (create.Result, error)
}
type Handler struct {
	db     *pgxpool.Pool
	tx     transaction
	create creator
}

func New(db *pgxpool.Pool, tx transaction, c creator) *Handler {
	return &Handler{db, tx, c}
}

type coordinate struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}
type command struct {
	ID       *uuid.UUID  `json:"command_id"`
	UserID   *uuid.UUID  `json:"user_id"`
	DriverID *uuid.UUID  `json:"driver_id"`
	Start    *coordinate `json:"start_point"`
	End      *coordinate `json:"end_point"`
	Price    *int64      `json:"price"`
	IssuedAt *time.Time  `json:"issued_at"`
}

func (h *Handler) Handle(ctx context.Context, data []byte) (bool, error) {
	var c command
	if err := json.Unmarshal(data, &c); err != nil {
		return false, fmt.Errorf("invalid JSON: %w", err)
	}

	if c.ID == nil || *c.ID == uuid.Nil || c.UserID == nil || c.DriverID == nil || c.Start == nil || c.End == nil || c.Start.Latitude == nil || c.Start.Longitude == nil || c.End.Latitude == nil || c.End.Longitude == nil || c.Price == nil || c.IssuedAt == nil || c.IssuedAt.IsZero() {
		return false, fmt.Errorf("missing required command field")
	}

	var duplicate bool

	err := h.tx.Do(ctx, func(ctx context.Context) error {
		db := postgres.Executor(ctx, h.db)
		// The transaction-scoped lock serializes concurrent deliveries of one command.
		if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, c.ID.String()); err != nil {
			return err
		}

		if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM processed_commands WHERE command_id=$1)`, *c.ID).Scan(&duplicate); err != nil {
			return err
		}

		if duplicate {
			return nil
		}

		result, err := h.create.Execute(ctx, create.Input{UserID: *c.UserID, DriverID: *c.DriverID, StartPoint: trip.Coordinates{Latitude: *c.Start.Latitude, Longitude: *c.Start.Longitude}, EndPoint: trip.Coordinates{Latitude: *c.End.Latitude, Longitude: *c.End.Longitude}, Price: *c.Price})
		if err != nil {
			return err
		}

		_, err = db.Exec(ctx, `INSERT INTO processed_commands(command_id,trip_id) VALUES ($1,$2)`, *c.ID, result.Trip.ID)

		return err
	})

	return duplicate, err
}
