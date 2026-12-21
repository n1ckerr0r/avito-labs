//go:build integration

package positions

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/n1ckerr0r/avito-labs/internal/infra/postgres/transaction"
)

type noopCancel struct{}

func (noopCancel) Cancel(context.Context, uuid.UUID) {
}

func TestSavePositionTransaction(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL is not set")
	}

	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	require.NoError(t, err)

	defer db.Close()

	id := uuid.New()
	_, err = db.Exec(ctx, `INSERT INTO trips(id,user_id,driver_id,start_latitude,start_longitude,end_latitude,end_longitude,price,status,started_at) VALUES($1,$2,$3,0,0,0,0,1,'active',now())`, id, uuid.New(), uuid.New())
	require.NoError(t, err)

	defer func() { _, _ = db.Exec(ctx, `DELETE FROM trips WHERE id=$1`, id) }()

	h, err := New(db, transaction.New(db, time.Second*5), noopCancel{}, time.Second*5, noop.NewMeterProvider().Meter("test"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)

	send := func(at time.Time) int {
		body := fmt.Sprintf(`{"coordinates":{"latitude":1,"longitude":2},"recorded_at":%q}`, at.UTC().Format(time.RFC3339))
		w := httptest.NewRecorder()
		h.Create(w, httptest.NewRequest("POST", "/", strings.NewReader(body)), id)

		return w.Code
	}
	now := time.Now().UTC().Truncate(time.Second)
	require.Equal(t, http.StatusCreated, send(now))
	require.Equal(t, http.StatusCreated, send(now.Add(-time.Hour)))

	var (
		last  time.Time
		count int
	)

	err = db.QueryRow(ctx, `SELECT last_position_at,(SELECT count(*) FROM trip_positions WHERE trip_id=$1) FROM trips WHERE id=$1`, id).Scan(&last, &count)
	require.NoError(t, err)
	require.True(t, last.Equal(now))
	require.Equal(t, 2, count)
	// Force the update to fail after the insert; both writes must roll back.
	_, err = db.Exec(ctx, `CREATE FUNCTION reject_position_update() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test failure'; END $$; CREATE TRIGGER reject_position_update BEFORE UPDATE OF last_position_at ON trips FOR EACH ROW EXECUTE FUNCTION reject_position_update()`)
	require.NoError(t, err)

	defer func() {
		_, _ = db.Exec(ctx, `DROP TRIGGER reject_position_update ON trips; DROP FUNCTION reject_position_update()`)
	}()

	require.Equal(t, http.StatusInternalServerError, send(now))

	err = db.QueryRow(ctx, `SELECT count(*) FROM trip_positions WHERE trip_id=$1`, id).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 2, count)
}
