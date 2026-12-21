// Package resilience provides context-aware outgoing-call policies.
package resilience

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"net"
	"time"
)

// Clock makes both waiting and time-based policies deterministic in tests.
type Clock interface {
	Now() time.Time
	Wait(context.Context, time.Duration) error
}
type RealClock struct{}

func (RealClock) Now() time.Time {
	return time.Now()
}

func (RealClock) Wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type Backoff struct {
	Attempts           int
	Initial, Max       time.Duration
	Multiplier, Jitter float64
}

func (b Backoff) Delay(attempt int, random float64) time.Duration {
	base := math.Min(float64(b.Max), float64(b.Initial)*math.Pow(b.Multiplier, float64(attempt)))
	return time.Duration(math.Min(float64(b.Max), base*(1+b.Jitter*(2*random-1))))
}

type RetryError struct {
	Cause    error
	After    time.Duration
	HasAfter bool
}

func (e *RetryError) Error() string {
	return e.Cause.Error()
}

func (e *RetryError) Unwrap() error {
	return e.Cause
}

func Retryable(err error) bool {
	var (
		retry   *RetryError
		network net.Error
	)

	return errors.As(err, &retry) || errors.As(err, &network) && network.Timeout()
}

func Do(ctx context.Context, clock Clock, b Backoff, retryable func(error) bool, call func(context.Context) error) error {
	var err error

	for attempt := 0; attempt < b.Attempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		err = call(ctx)
		if err == nil || !retryable(err) || attempt+1 == b.Attempts {
			return err
		}

		delay := b.Delay(attempt, rand.Float64()) //nolint:gosec // Scheduling jitter does not require cryptographic randomness.

		var retry *RetryError
		if errors.As(err, &retry) && (retry.HasAfter || retry.After > 0) {
			delay = retry.After
		}

		if err = clock.Wait(ctx, delay); err != nil {
			return err
		}
	}

	return err
}
