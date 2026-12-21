//go:build integration

package kafka_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kgo"
)

// Run after temporarily restarting the broker while the service remains running.
func TestConsumerAfterBrokerRestart(t *testing.T) {
	if os.Getenv("LAB4_RECOVERY_TEST") != "1" {
		t.Skip("set LAB4_RECOVERY_TEST=1 after restarting the broker")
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
	body := fmt.Sprintf(`{"command_id":%q,"user_id":%q,"driver_id":%q,"start_point":{"latitude":59,"longitude":30},"end_point":{"latitude":60,"longitude":31},"price":100,"issued_at":%q}`, command, user, driver, time.Now().UTC().Format(time.RFC3339))
	require.NoError(t, producer.ProduceSync(ctx, &kgo.Record{Topic: commandsTopic, Key: []byte(driver.String()), Value: []byte(body)}).FirstErr())
	require.Eventually(t, func() bool {
		var exists bool

		err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM processed_commands WHERE command_id=$1)`, command).Scan(&exists)

		return err == nil && exists
	}, 30*time.Second, 200*time.Millisecond)
}
