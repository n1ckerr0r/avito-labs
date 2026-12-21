package positions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/metric"

	api "github.com/n1ckerr0r/avito-labs/internal/generated"
	"github.com/n1ckerr0r/avito-labs/internal/http/domainerror"
	"github.com/n1ckerr0r/avito-labs/internal/http/httputil"
	"github.com/n1ckerr0r/avito-labs/internal/model"
	positionrepo "github.com/n1ckerr0r/avito-labs/internal/repository/positions"
	positionuc "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/positions"
)

type txManager interface {
	Do(context.Context, func(context.Context) error) error
}
type canceller interface {
	Cancel(context.Context, uuid.UUID)
}
type Handler struct {
	service *positionuc.Service
	logger  *slog.Logger
}

func New(db *pgxpool.Pool, tx txManager, c canceller, timeout time.Duration, m metric.Meter, logger *slog.Logger) (*Handler, error) {
	s, err := positionuc.New(positionrepo.New(db), tx, c, timeout, m)
	if err != nil {
		return nil, err
	}

	return &Handler{s, logger}, nil
}

func NewWithService(s *positionuc.Service, logger *slog.Logger) *Handler {
	return &Handler{s, logger}
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	var body struct {
		Coordinates *struct {
			Latitude  *float64 `json:"latitude"`
			Longitude *float64 `json:"longitude"`
		} `json:"coordinates"`
		RecordedAt *time.Time `json:"recorded_at"`
	}

	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()

	err := dec.Decode(&body)
	if err == nil {
		var extra any
		if e := dec.Decode(&extra); e != io.EOF {
			err = errors.New("invalid JSON")
		}
	}

	if err != nil || body.Coordinates == nil || body.Coordinates.Latitude == nil || body.Coordinates.Longitude == nil || body.RecordedAt == nil {
		httputil.WriteProblem(w, r, 400, httputil.Problem("invalid_request", "Invalid request", "Invalid coordinates or recorded_at", 400))
		return
	}

	p, err := h.service.Add(r.Context(), positionuc.Position{TripID: id, Coordinates: model.Coordinates{Latitude: *body.Coordinates.Latitude, Longitude: *body.Coordinates.Longitude}, RecordedAt: *body.RecordedAt})
	if err != nil {
		h.writeError(w, r, err)
		return
	}

	httputil.WriteJSON(w, 201, toAPI(p))
}

func toAPI(p positionuc.Position) api.TripPosition {
	return api.TripPosition{Id: p.ID, TripId: p.TripID, Coordinates: api.Coordinates{Latitude: p.Coordinates.Latitude, Longitude: p.Coordinates.Longitude}, RecordedAt: p.RecordedAt}
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	ps, err := h.service.List(r.Context(), id, nil, nil, 0)
	if err != nil {
		h.writeError(w, r, err)
		return
	}

	out := make([]api.TripPosition, 0, len(ps))
	for _, p := range ps {
		out = append(out, toAPI(p))
	}

	httputil.WriteJSON(w, 200, api.TripPositionsResponse{Positions: out})
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, problem := domainerror.Problem(err)
	if status == 500 {
		h.logger.ErrorContext(r.Context(), "positions request failed", "error", err)
	}

	httputil.WriteProblem(w, r, status, problem)
}
