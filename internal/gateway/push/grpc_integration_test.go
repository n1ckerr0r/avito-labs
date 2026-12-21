//go:build integration

package push

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"
)

func TestRealPushGRPC(t *testing.T) {
	addr := os.Getenv("PUSH_GRPC_ADDR")
	if addr == "" {
		t.Skip("PUSH_GRPC_ADDR is not set")
	}

	client, err := NewGRPC(addr, 3*time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)), noop.NewMeterProvider().Meter("test"))
	require.NoError(t, err)

	defer client.Close()

	require.NoError(t, client.Request(context.Background(), uuid.New(), uuid.New()))
}
