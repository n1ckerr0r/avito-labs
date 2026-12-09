//go:build integration

package kafka_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	reflectionpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/n1ckerr0r/avito-labs/internal/generated/trip/v1"
)

const commandsTopic = "trip.commands.v1"

// TestEndToEnd requires a running service and the isolated lab-4 environment.
func TestEndToEnd(t *testing.T) {
	addr := os.Getenv("LAB4_GRPC_ADDR")
	if addr == "" {
		t.Skip("set LAB4_GRPC_ADDR to a running service")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	require.NoError(t, err)

	defer pool.Close()

	brokers := strings.Split(os.Getenv("BROKER_BROKERS"), ",")
	producer, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	require.NoError(t, err)

	defer producer.Close()

	reader, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumerGroup("lab4-test-"+uuid.NewString()), kgo.ConsumeTopics("trip.events.v1", "trip.commands.v1.dlq"), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	require.NoError(t, err)

	defer reader.Close()

	id, driver, user := uuid.New(), uuid.New(), uuid.New()
	cmd := fmt.Sprintf(`{"command_id":%q,"user_id":%q,"driver_id":%q,"start_point":{"latitude":59,"longitude":30},"end_point":{"latitude":60,"longitude":31},"price":100,"issued_at":%q}`, id, user, driver, time.Now().UTC().Format(time.RFC3339))
	send := func(key string, value []byte) *kgo.Record {
		t.Helper()

		record := &kgo.Record{Topic: commandsTopic, Key: []byte(key), Value: value}
		require.NoError(t, producer.ProduceSync(ctx, record).FirstErr())

		return record
	}
	send(driver.String(), []byte(cmd))
	send(driver.String(), []byte(cmd))
	badKey := driver.String()
	send(badKey, []byte(`{bad json`))
	marker := send(driver.String(), []byte(cmd))

	var tripID string

	require.Eventually(t, func() bool {
		return pool.QueryRow(ctx, `SELECT trip_id::text FROM processed_commands WHERE command_id=$1`, id).Scan(&tripID) == nil
	}, 20*time.Second, 100*time.Millisecond)
	// The duplicate and the malformed record are in the log after the first command.
	// Wait for the DLQ and then check that the inbox contains exactly one row.
	foundDLQ := false
	for !foundDLQ && ctx.Err() == nil {
		fetches := reader.PollRecords(ctx, 100)
		fetches.EachRecord(func(r *kgo.Record) {
			if r.Topic == "trip.commands.v1.dlq" && string(r.Key) == badKey {
				foundDLQ = true

				headers := map[string]bool{}
				for _, h := range r.Headers {
					headers[h.Key] = len(h.Value) > 0
				}

				for _, name := range []string{"dlq.reason", "dlq.error", "dlq.original_topic", "dlq.original_partition", "dlq.original_offset", "dlq.occurred_at"} {
					require.True(t, headers[name], name)
				}
			}
		})
	}

	require.True(t, foundDLQ)

	group := os.Getenv("CONSUMER_GROUP")
	if group == "" {
		group = "trip-service"
	}

	require.Eventually(t, func() bool {
		offsets, err := kadm.NewClient(producer).FetchOffsets(ctx, group)
		if err != nil {
			return false
		}

		offset, ok := offsets.Lookup(marker.Topic, marker.Partition)

		return ok && offset.Err == nil && offset.At > marker.Offset
	}, 20*time.Second, 100*time.Millisecond, "consumer must commit the valid record after the malformed record")
	require.Eventually(t, func() bool {
		groups, err := kadm.NewClient(producer).Lag(ctx, group)
		if err != nil {
			return false
		}

		g, ok := groups[group]
		if !ok || g.Error() != nil || len(g.Lag[commandsTopic]) == 0 {
			return false
		}

		for _, part := range g.Lag[commandsTopic] {
			if part.Err != nil || part.Lag != 0 {
				return false
			}
		}

		return true
	}, 20*time.Second, 200*time.Millisecond, "consumer group lag must reach zero")

	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM trips WHERE driver_id=$1`, driver).Scan(&count))
	require.Equal(t, 1, count)

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)

	defer conn.Close()

	client := pb.NewTripServiceClient(conn)
	health, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	require.NoError(t, err)
	require.Equal(t, healthpb.HealthCheckResponse_SERVING, health.Status)

	reflectStream, err := reflectionpb.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
	require.NoError(t, err)
	require.NoError(t, reflectStream.Send(&reflectionpb.ServerReflectionRequest{MessageRequest: &reflectionpb.ServerReflectionRequest_ListServices{ListServices: ""}}))
	response, err := reflectStream.Recv()
	require.NoError(t, err)

	names := make([]string, 0, len(response.GetListServicesResponse().GetService()))
	for _, service := range response.GetListServicesResponse().GetService() {
		names = append(names, service.GetName())
	}

	require.Contains(t, names, "tripgo.trip.v1.TripService")
	require.NoError(t, reflectStream.CloseSend())

	got, err := client.GetTrip(ctx, &pb.GetTripRequest{TripId: tripID})
	require.NoError(t, err)
	require.Equal(t, driver.String(), got.DriverId)

	if httpURL := os.Getenv("LAB4_HTTP_URL"); httpURL != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(httpURL, "/")+"/api/v1/trips/"+tripID, nil) //nolint:gosec // Explicit local integration endpoint.
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req) //nolint:gosec // Explicit local integration endpoint.
		require.NoError(t, err)

		defer resp.Body.Close()

		require.Equal(t, http.StatusOK, resp.StatusCode)

		var httpTrip struct {
			ID       string `json:"id"`
			DriverID string `json:"driver_id"`
			Price    int64  `json:"price"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&httpTrip))
		require.Equal(t, got.Id, httpTrip.ID)
		require.Equal(t, got.DriverId, httpTrip.DriverID)
		require.Equal(t, got.Price, httpTrip.Price)
	}

	watch, err := client.WatchTripPositions(ctx, &pb.WatchTripPositionsRequest{TripId: tripID})
	require.NoError(t, err)
	_, err = watch.Header()
	require.NoError(t, err)
	added, err := client.AddPosition(ctx, &pb.AddPositionRequest{TripId: tripID, Coordinates: &pb.Coordinates{Latitude: 59, Longitude: 30}, RecordedAt: timestamppb.Now()})
	require.NoError(t, err)
	received, err := watch.Recv()
	require.NoError(t, err)
	require.Equal(t, added.Id, received.Id)

	traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
	parentID := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	tracedCtx := metadata.AppendToOutgoingContext(ctx, "traceparent", "00-"+traceID+"-"+parentID+"-01")
	_, err = client.FinishTrip(tracedCtx, &pb.FinishTripRequest{TripId: tripID})
	require.NoError(t, err)
	_, err = watch.Recv()
	require.ErrorIs(t, err, io.EOF)

	foundEvent := false
	for !foundEvent && ctx.Err() == nil {
		fetches := reader.PollRecords(ctx, 100)
		fetches.EachRecord(func(r *kgo.Record) {
			if r.Topic == "trip.events.v1" && string(r.Key) == tripID {
				var event map[string]any
				require.NoError(t, json.Unmarshal(r.Value, &event))
				require.Equal(t, "trip.completed", event["event_type"])

				headers := map[string]string{}
				for _, h := range r.Headers {
					headers[h.Key] = string(h.Value)
				}

				require.Equal(t, event["event_id"], headers["event_id"])
				require.Equal(t, "application/json", headers["content-type"])
				require.Contains(t, headers["traceparent"], traceID)

				foundEvent = true
			}
		})
	}

	require.True(t, foundEvent)
}
