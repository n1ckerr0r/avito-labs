//go:generate go tool mockgen -source=resilient.go -destination=resilient_mocks_test.go -package=push
package push

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/n1ckerr0r/avito-labs/internal/infra/resilience"
)

var (
	ErrLimited     = errors.New("push rate limit exceeded")
	ErrCircuitOpen = errors.New("push circuit open")
)

type Gateway interface {
	Request(context.Context, uuid.UUID, uuid.UUID) error
	Close()
}
type Resilient struct {
	next      Gateway
	clock     resilience.Clock
	backoff   resilience.Backoff
	limiter   *resilience.Limiter
	breaker   *resilience.Breaker
	decisions metric.Int64Counter
	budget    time.Duration
}

type Policy struct {
	Backoff                                  resilience.Backoff
	RPS                                      float64
	Burst, BreakerFailures, BreakerSuccesses int
	BreakerPause, Budget                     time.Duration
}

func NewResilient(ctx context.Context, next Gateway, policy Policy, meter metric.Meter) (*Resilient, error) {
	decisions, err := meter.Int64Counter("tripgo.ratelimit.decisions")
	if err != nil {
		return nil, err
	}

	transitions, err := meter.Int64Counter("tripgo.circuitbreaker.transitions")
	if err != nil {
		return nil, err
	}

	clock := resilience.RealClock{}
	breaker := resilience.NewBreaker(clock, policy.BreakerFailures, policy.BreakerSuccesses, policy.BreakerPause, func(state string) {
		transitions.Add(ctx, 1, metric.WithAttributes(attribute.String("state", state)))
	})

	return &Resilient{next: next, clock: clock, backoff: policy.Backoff, limiter: resilience.NewLimiter(clock, policy.RPS, policy.Burst), breaker: breaker, decisions: decisions, budget: policy.Budget}, nil
}

func retryPush(err error) bool {
	code := status.Code(err)
	return resilience.Retryable(err) || code == codes.Unavailable || code == codes.ResourceExhausted || code == codes.DeadlineExceeded
}

func (r *Resilient) Request(ctx context.Context, trip, driver uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, r.budget)
	defer cancel()

	return resilience.Do(ctx, r.clock, r.backoff, retryPush, func(ctx context.Context) error {
		result := "allowed"

		allowed := r.limiter.Allow(ctx)
		if !allowed {
			result = "rejected"
		}

		r.decisions.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))

		if !allowed {
			return ErrLimited
		}

		done, ok := r.breaker.Acquire()
		if !ok {
			return ErrCircuitOpen
		}

		err := r.next.Request(ctx, trip, driver)
		done(err == nil || !retryPush(err))

		return err
	})
}

func (r *Resilient) Close() {
	r.next.Close()
}
