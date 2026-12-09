//go:build integration

package kafka_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kgo"
)

func TestKafkaTraceReachesDatabase(t *testing.T) {
	jaeger := os.Getenv("LAB4_JAEGER_URL")
	if jaeger == "" {
		t.Skip("set LAB4_JAEGER_URL for Jaeger integration")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	require.NoError(t, err)

	defer pool.Close()

	producer, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(os.Getenv("BROKER_BROKERS"), ",")...))
	require.NoError(t, err)

	defer producer.Close()

	command, driver, user := uuid.New(), uuid.New(), uuid.New()
	traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
	parent := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	body := fmt.Sprintf(`{"command_id":%q,"user_id":%q,"driver_id":%q,"start_point":{"latitude":59,"longitude":30},"end_point":{"latitude":60,"longitude":31},"price":100,"issued_at":%q}`, command, user, driver, time.Now().UTC().Format(time.RFC3339))
	record := &kgo.Record{Topic: commandsTopic, Key: []byte(driver.String()), Value: []byte(body), Headers: []kgo.RecordHeader{{Key: "traceparent", Value: []byte("00-" + traceID + "-" + parent + "-01")}}}
	require.NoError(t, producer.ProduceSync(ctx, record).FirstErr())
	require.Eventually(t, func() bool {
		var exists bool

		err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM processed_commands WHERE command_id=$1)`, command).Scan(&exists)

		return err == nil && exists
	}, 20*time.Second, 100*time.Millisecond)
	httpClient := &http.Client{Timeout: 2 * time.Second}
	require.Eventually(t, func() bool {
		resp, err := httpClient.Get(strings.TrimRight(jaeger, "/") + "/api/traces/" + traceID) //nolint:gosec // Explicit local integration endpoint.
		if err != nil {
			return false
		}
		defer resp.Body.Close()

		var v struct {
			Data []struct {
				Spans []struct {
					OperationName string `json:"operationName"`
				} `json:"spans"`
			} `json:"data"`
		}
		if json.NewDecoder(resp.Body).Decode(&v) != nil {
			return false
		}

		consume, db := false, false

		for _, tr := range v.Data {
			for _, span := range tr.Spans {
				if span.OperationName == "consume" {
					consume = true
				}

				if span.OperationName == "SELECT" || span.OperationName == "INSERT" {
					db = true
				}
			}
		}

		return consume && db
	}, 25*time.Second, 500*time.Millisecond, "expected consume and database spans in the propagated trace")
}
