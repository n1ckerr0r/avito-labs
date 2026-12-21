package create_test

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	trip "github.com/n1ckerr0r/avito-labs/internal/domain/trip"
	api "github.com/n1ckerr0r/avito-labs/internal/generated"
	"github.com/n1ckerr0r/avito-labs/internal/http/trip/create"
	"github.com/n1ckerr0r/avito-labs/internal/model"
	usecase "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/create"
)

const validBody = `{"user_id":"11111111-1111-1111-1111-111111111111","driver_id":"22222222-2222-2222-2222-222222222222","start_point":{"latitude":1,"longitude":1},"end_point":{"latitude":2,"longitude":2},"price":500}`

type handlerFixture struct {
	uc      *MocktripCreator
	metrics *Mockmetrics
	logger  *Mocklogger
	input   usecase.Input
	key     uuid.UUID
	result  model.Trip
}

func newHandlerFixture(t *testing.T) handlerFixture {
	ctrl := gomock.NewController(t)
	key := uuid.MustParse("44444444-4444-4444-4444-444444444444")
	hash := sha256.Sum256([]byte(validBody))

	return handlerFixture{
		uc: NewMocktripCreator(ctrl), metrics: NewMockmetrics(ctrl), logger: NewMocklogger(ctrl), key: key,
		input:  usecase.Input{UserID: uuid.MustParse("11111111-1111-1111-1111-111111111111"), DriverID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), StartPoint: trip.Coordinates{Latitude: 1, Longitude: 1}, EndPoint: trip.Coordinates{Latitude: 2, Longitude: 2}, Price: 500, IdempotencyKey: &key, RequestHash: hash[:]},
		result: model.Trip{ID: uuid.MustParse("33333333-3333-3333-3333-333333333333"), Status: string(trip.StatusActive)},
	}
}

func (f handlerFixture) request(body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/trips", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	create.New(f.uc, f.metrics, f.logger).Handle(rec, req, api.CreateTripParams{IdempotencyKey: &f.key})

	return rec
}

func TestHandler_Created(t *testing.T) {
	f := newHandlerFixture(t)
	f.uc.EXPECT().Execute(gomock.Any(), f.input).Return(usecase.Result{Trip: f.result, Created: true}, nil)
	f.metrics.EXPECT().IncCreated(gomock.Any())
	f.logger.EXPECT().InfoContext(gomock.Any(), "trip created", "trip_id", f.result.ID)
	rec := f.request(validBody)
	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, "/api/v1/trips/"+f.result.ID.String(), rec.Header().Get("Location"))
}

func TestHandler_Replay(t *testing.T) {
	f := newHandlerFixture(t)
	f.uc.EXPECT().Execute(gomock.Any(), f.input).Return(usecase.Result{Trip: f.result}, nil)
	rec := f.request(validBody)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Header().Get("Location"))
}

func checkProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	assert.Equal(t, status, rec.Code)
	assert.Empty(t, rec.Header().Get("Location"))

	var problem api.Problem
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &problem))
	assert.Equal(t, code, problem.Code)
}

func TestHandler_InvalidBody(t *testing.T) {
	f := newHandlerFixture(t)
	checkProblem(t, f.request("{}"), http.StatusBadRequest, "invalid_request")
}

func TestHandler_Busy(t *testing.T) {
	f := newHandlerFixture(t)
	f.uc.EXPECT().Execute(gomock.Any(), f.input).Return(usecase.Result{}, trip.ErrDriverBusy)
	checkProblem(t, f.request(validBody), http.StatusConflict, "driver_busy")
}

func TestHandler_InternalError(t *testing.T) {
	f := newHandlerFixture(t)
	f.uc.EXPECT().Execute(gomock.Any(), f.input).Return(usecase.Result{}, assert.AnError)
	rec := f.request(validBody)
	checkProblem(t, rec, http.StatusInternalServerError, "internal_error")
	assert.NotContains(t, rec.Body.String(), assert.AnError.Error())
}
