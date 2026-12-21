// Package positions stores trip coordinates in PostgreSQL.
package positions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	trip "github.com/n1ckerr0r/avito-labs/internal/domain/trip"
	"github.com/n1ckerr0r/avito-labs/internal/infra/postgres"
	positionuc "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/positions"
)

type Repository struct{ db *pgxpool.Pool }

func New(db *pgxpool.Pool) *Repository {
	return &Repository{db}
}

func (r *Repository) Save(ctx context.Context, p positionuc.Position) (positionuc.Position, error) {
	db := postgres.Executor(ctx, r.db)

	var state string

	err := db.QueryRow(ctx, `SELECT status FROM trips WHERE id=$1 FOR UPDATE`, p.TripID).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, trip.ErrTripNotFound
	}

	if err != nil {
		return p, fmt.Errorf("lock trip: %w", err)
	}

	if state != "active" {
		return p, trip.ErrTripCompleted
	}

	if err = db.QueryRow(ctx, `INSERT INTO trip_positions(trip_id,latitude,longitude,recorded_at) VALUES ($1,$2,$3,$4) RETURNING id`, p.TripID, p.Coordinates.Latitude, p.Coordinates.Longitude, p.RecordedAt).Scan(&p.ID); err != nil {
		return p, fmt.Errorf("insert position: %w", err)
	}

	_, err = db.Exec(ctx, `UPDATE trips SET last_position_at=GREATEST(last_position_at,$2) WHERE id=$1`, p.TripID, p.RecordedAt)

	return p, err
}

func (r *Repository) List(ctx context.Context, id uuid.UUID, from, to *time.Time, limit int) ([]positionuc.Position, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM trips WHERE id=$1)`, id).Scan(&exists); err != nil {
		return nil, err
	}

	if !exists {
		return nil, trip.ErrTripNotFound
	}

	rows, err := r.db.Query(ctx, `SELECT id,latitude,longitude,recorded_at FROM trip_positions WHERE trip_id=$1 AND ($2::timestamptz IS NULL OR recorded_at >= $2) AND ($3::timestamptz IS NULL OR recorded_at <= $3) ORDER BY recorded_at,id LIMIT NULLIF($4,0)`, id, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]positionuc.Position, 0)

	for rows.Next() {
		p := positionuc.Position{TripID: id}
		if err = rows.Scan(&p.ID, &p.Coordinates.Latitude, &p.Coordinates.Longitude, &p.RecordedAt); err != nil {
			return nil, err
		}

		out = append(out, p)
	}

	return out, rows.Err()
}
