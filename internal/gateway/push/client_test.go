package push

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/n1ckerr0r/avito-labs/internal/infra/resilience"
)

func TestRequest(t *testing.T) {
	trip, driver := uuid.New(), uuid.New()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/push", r.URL.Path)

		var body struct {
			RecipientID uuid.UUID         `json:"recipient_id"`
			Kind        string            `json:"kind"`
			Data        map[string]string `json:"data"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, driver, body.RecipientID)
		assert.Equal(t, "REQUEST_POSITION", body.Kind)
		assert.Equal(t, trip.String(), body.Data["trip_id"])
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	client := New(server.URL, time.Second)
	defer client.Close()

	require.NoError(t, client.Request(context.Background(), trip, driver))
}

func TestRequestError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer server.Close()

	client := New(server.URL, time.Second)
	defer client.Close()

	require.Error(t, client.Request(context.Background(), uuid.New(), uuid.New()))
}

func TestHTTPRetryClassification(t *testing.T) {
	for _, tt := range []struct {
		status int
		retry  bool
	}{
		{http.StatusBadRequest, false},
		{http.StatusUnauthorized, false},
		{http.StatusNotFound, false},
		{http.StatusTooManyRequests, true},
		{http.StatusServiceUnavailable, true},
	} {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(tt.status)
			}))
			defer server.Close()

			client := New(server.URL, time.Second)
			defer client.Close()

			err := client.Request(context.Background(), uuid.New(), uuid.New())
			require.Error(t, err)
			assert.Equal(t, tt.retry, retryPush(err))
		})
	}
}

func TestRetryAfterHeader(t *testing.T) {
	for _, tt := range []struct {
		header string
		delay  time.Duration
		valid  bool
	}{
		{"3", 3 * time.Second, true}, {"0", 0, true}, {"Wed, 21 Oct 2015 07:28:00 GMT", 0, true}, {"invalid", 0, false},
	} {
		t.Run(tt.header, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", tt.header)
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer server.Close()

			client := New(server.URL, time.Second)
			defer client.Close()

			err := client.Request(context.Background(), uuid.New(), uuid.New())

			var retry *resilience.RetryError
			require.ErrorAs(t, err, &retry)
			assert.Equal(t, tt.delay, retry.After)
			assert.Equal(t, tt.valid, retry.HasAfter)
		})
	}
}
