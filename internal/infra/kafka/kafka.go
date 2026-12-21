// Package kafka publishes trip events and consumes trip commands.
package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/n1ckerr0r/avito-labs/internal/infra/resilience"
	"github.com/n1ckerr0r/avito-labs/internal/model"
)

type Handler interface {
	Handle(context.Context, []byte) (bool, error)
}
type Bus struct {
	publishTimeout               time.Duration
	producer                     *kgo.Client
	retry                        resilience.Backoff
	brokers                      []string
	events, commands, dlq, group string
	logger                       *slog.Logger
	published, consumed          metric.Int64Counter
	duration                     metric.Float64Histogram
	cancel                       context.CancelFunc
	done                         chan struct{}
}

func New(brokers []string, events, commands, dlq, group string, logger *slog.Logger, m metric.Meter, publishTimeout time.Duration) (*Bus, error) {
	p, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.RecordDeliveryTimeout(publishTimeout), kgo.RecordRetries(0))
	if err != nil {
		return nil, err
	}

	pub, err := m.Int64Counter("tripgo.events.published")
	if err != nil {
		p.Close()
		return nil, err
	}

	con, err := m.Int64Counter("tripgo.commands.consumed")
	if err != nil {
		p.Close()
		return nil, err
	}

	dur, err := m.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		p.Close()
		return nil, err
	}

	_, err = m.Int64ObservableGauge("tripgo.consumer.lag", metric.WithInt64Callback(func(ctx context.Context, obs metric.Int64Observer) error {
		queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()

		groups, e := kadm.NewClient(p).Lag(queryCtx, group)
		if e != nil {
			return nil
		}

		g, ok := groups[group]
		if !ok || g.Error() != nil {
			return nil
		}

		var lag int64

		for _, part := range g.Lag[commands] {
			if part.Err != nil {
				return nil
			}

			lag += part.Lag
		}

		obs.Observe(lag)

		return nil
	}))
	if err != nil {
		p.Close()
		return nil, err
	}

	return &Bus{publishTimeout: publishTimeout, producer: p, brokers: brokers, events: events, commands: commands, dlq: dlq, group: group, logger: logger, published: pub, consumed: con, duration: dur, done: make(chan struct{})}, nil
}

func (b *Bus) SetRetry(policy resilience.Backoff) {
	b.retry = policy
}

func (b *Bus) PublishCompleted(ctx context.Context, t model.Trip) {
	ctx, span := otel.Tracer("trip-service/kafka").Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(attribute.String("messaging.destination.name", b.events)))
	defer span.End()

	id := uuid.NewString()
	now := time.Now().UTC()
	payload, err := json.Marshal(struct {
		EventID    string     `json:"event_id"`
		EventType  string     `json:"event_type"`
		TripID     uuid.UUID  `json:"trip_id"`
		UserID     uuid.UUID  `json:"user_id"`
		DriverID   uuid.UUID  `json:"driver_id"`
		Price      int64      `json:"price"`
		StartedAt  time.Time  `json:"started_at"`
		FinishedAt *time.Time `json:"finished_at"`
		OccurredAt time.Time  `json:"occurred_at"`
	}{id, "trip.completed", t.ID, t.UserID, t.DriverID, t.Price, t.StartedAt, t.FinishedAt, now})
	start := time.Now()

	if err == nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), b.publishTimeout)
		defer cancel()

		record := &kgo.Record{Topic: b.events, Key: []byte(t.ID.String()), Value: payload, Headers: []kgo.RecordHeader{{Key: "event_type", Value: []byte("trip.completed")}, {Key: "event_id", Value: []byte(id)}, {Key: "content-type", Value: []byte("application/json")}}}
		inject(ctx, record)

		err = b.publish(ctx, record)
	}

	result := "ok"
	if err != nil {
		result = "error"

		b.logger.ErrorContext(ctx, "publish trip completed", "trip_id", t.ID, "error", err)
	}

	b.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", "trip.completed"), attribute.String("result", result)))
	b.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("messaging.destination.name", b.events)))
}

func (b *Bus) Start(h Handler) {
	ctx, cancel := context.WithCancel(context.Background())

	b.cancel = cancel
	go func() {
		defer close(b.done)

		for ctx.Err() == nil {
			err := b.consume(ctx, h)
			if err != nil && ctx.Err() == nil {
				b.logger.Error("consumer restarting", "error", err)

				select {
				case <-ctx.Done():
				case <-time.After(time.Second):
				}
			}
		}
	}()
}

func (b *Bus) consume(ctx context.Context, h Handler) error {
	client, err := kgo.NewClient(kgo.SeedBrokers(b.brokers...), kgo.ConsumerGroup(b.group), kgo.ConsumeTopics(b.commands), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll())
	if err != nil {
		return err
	}
	defer client.Close()

	for ctx.Err() == nil {
		fetches := client.PollRecords(ctx, 128)
		if ctx.Err() != nil {
			client.AllowRebalance()
			break
		}

		for _, e := range fetches.Errors() {
			b.logger.Error("kafka fetch", "topic", e.Topic, "partition", e.Partition, "error", e.Err)
		}

		var wg sync.WaitGroup

		sem := make(chan struct{}, 8)
		errs := make(chan error, 128)

		fetches.EachPartition(func(p kgo.FetchTopicPartition) {
			if len(p.Records) == 0 {
				return
			}

			wg.Add(1)
			go func() {
				defer wg.Done()

				sem <- struct{}{}
				defer func() { <-sem }()

				for _, r := range p.Records {
					// Complete in-flight records even if shutdown has begun.
					workCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					workCtx = extract(workCtx, r)
					workCtx, span := otel.Tracer("trip-service/kafka").Start(workCtx, "consume", trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(attribute.String("messaging.destination.name", r.Topic)))
					dup, e := h.Handle(workCtx, r.Value)

					result := "ok"
					if dup {
						result = "duplicate"
					}

					if e != nil {
						result = "dlq"

						b.logger.Error("command processing failed; sending to DLQ", "error", e, "partition", r.Partition, "offset", r.Offset)

						headers := append([]kgo.RecordHeader(nil), r.Headers...)
						for k, v := range map[string]string{"dlq.reason": "processing_failed", "dlq.error": e.Error(), "dlq.original_topic": r.Topic, "dlq.original_partition": strconv.Itoa(int(r.Partition)), "dlq.original_offset": strconv.FormatInt(r.Offset, 10), "dlq.occurred_at": time.Now().UTC().Format(time.RFC3339Nano)} {
							headers = append(headers, kgo.RecordHeader{Key: k, Value: []byte(v)})
						}

						e = b.publish(workCtx, &kgo.Record{Topic: b.dlq, Key: r.Key, Value: r.Value, Headers: headers})
					}

					if e == nil {
						e = client.CommitRecords(workCtx, r)
					}

					if e == nil {
						b.consumed.Add(workCtx, 1, metric.WithAttributes(attribute.String("result", result)))
					}

					span.End()
					cancel()

					if e != nil {
						errs <- fmt.Errorf("process or commit: %w", e)
						return
					}

					if ctx.Err() != nil {
						return
					}
				}
			}()
		})
		wg.Wait()
		client.AllowRebalance()
		close(errs)

		if e := <-errs; e != nil {
			return e
		}
	}

	return nil
}

func (b *Bus) Close(ctx context.Context) error {
	if b.cancel != nil {
		b.cancel()

		select {
		case <-b.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	b.producer.Close()

	return nil
}

// W3C trace context is carried in Kafka headers, not in message bodies.
func inject(ctx context.Context, r *kgo.Record) {
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)

	for k, v := range carrier {
		r.Headers = append(r.Headers, kgo.RecordHeader{Key: k, Value: []byte(v)})
	}
}

func extract(ctx context.Context, r *kgo.Record) context.Context {
	carrier := propagation.MapCarrier{}
	for _, h := range r.Headers {
		carrier[h.Key] = string(h.Value)
	}

	return otel.GetTextMapPropagator().Extract(ctx, carrier)
}

func (b *Bus) publish(ctx context.Context, record *kgo.Record) error {
	ctx, cancel := context.WithTimeout(ctx, b.publishTimeout)
	defer cancel()

	policy := b.retry
	if policy.Attempts == 0 {
		policy = resilience.Backoff{Attempts: 1}
	}

	return resilience.Do(ctx, resilience.RealClock{}, policy, func(err error) bool {
		return kerr.IsRetriable(err) || resilience.Retryable(err) || errors.Is(err, kgo.ErrRecordRetries) || errors.Is(err, kgo.ErrRecordTimeout)
	}, func(ctx context.Context) error {
		return b.producer.ProduceSync(ctx, record).FirstErr()
	})
}
