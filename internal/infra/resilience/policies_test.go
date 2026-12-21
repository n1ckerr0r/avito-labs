package resilience

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

type fakeClock struct {
	mu    sync.Mutex
	at    time.Time
	waits []time.Duration
}

func (f *fakeClock) Now() time.Time          { f.mu.Lock(); defer f.mu.Unlock(); return f.at }
func (f *fakeClock) advance(d time.Duration) { f.mu.Lock(); defer f.mu.Unlock(); f.at = f.at.Add(d) }

func (f *fakeClock) Wait(ctx context.Context, d time.Duration) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.waits = append(f.waits, d)
	f.at = f.at.Add(d)

	return nil
}

func TestBackoffFormula(t *testing.T) {
	b := Backoff{Attempts: 5, Initial: 100 * time.Millisecond, Max: time.Second, Multiplier: 2, Jitter: .2}
	for i, want := range []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond, time.Second} {
		assert.Equal(t, want, b.Delay(i, .5))
		assert.GreaterOrEqual(t, b.Delay(i, 0), time.Duration(float64(want)*.8))
		assert.LessOrEqual(t, b.Delay(i, 1), min(time.Duration(float64(want)*1.2), time.Second))
	}
}

func TestRetryAttemptsAndRetryAfter(t *testing.T) {
	clock := &fakeClock{}
	b := Backoff{Attempts: 3, Initial: time.Second, Max: time.Second, Multiplier: 2}
	calls := 0
	sentinel := errors.New("busy")
	err := Do(context.Background(), clock, b, Retryable, func(context.Context) error { calls++; return &RetryError{Cause: sentinel, After: 3 * time.Second} })
	require.ErrorIs(t, err, sentinel)
	assert.Equal(t, 3, calls)
	assert.Equal(t, []time.Duration{3 * time.Second, 3 * time.Second}, clock.waits)
}

func TestPermanentError(t *testing.T) {
	clock := &fakeClock{}
	calls := 0
	err := Do(context.Background(), clock, Backoff{Attempts: 3}, Retryable, func(context.Context) error { calls++; return assert.AnError })
	require.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, 1, calls)
	assert.Empty(t, clock.waits)
}

func TestCancellationDuringBackoff(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx, cancel := context.WithCancel(context.Background())
	clock := &fakeClock{}
	calls := 0
	err := Do(ctx, clock, Backoff{Attempts: 3}, Retryable, func(context.Context) error { calls++; cancel(); return &RetryError{Cause: assert.AnError} })
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, calls)
	require.ErrorIs(t, (RealClock{}).Wait(ctx, time.Hour), context.Canceled)
}

func TestBucketRefillAndBurst(t *testing.T) {
	clock := &fakeClock{}

	l := NewLimiter(clock, 10, 3)
	for range 3 {
		require.True(t, l.Allow(context.Background()))
	}

	require.False(t, l.Allow(context.Background()))

	for range 10 {
		clock.advance(100 * time.Millisecond)
		require.True(t, l.Allow(context.Background()))
		require.False(t, l.Allow(context.Background()))
	}

	clock.advance(time.Hour)

	for range 3 {
		require.True(t, l.Allow(context.Background()))
	}

	require.False(t, l.Allow(context.Background()))
}

func TestConcurrentBucket(t *testing.T) {
	defer goleak.VerifyNone(t)

	clock := &fakeClock{}
	l := NewLimiter(clock, 10, 10)

	var wg sync.WaitGroup

	accepted := make(chan bool, 100)

	for range 100 {
		wg.Go(func() { accepted <- l.Allow(context.Background()) })
	}

	wg.Wait()
	close(accepted)

	count := 0

	for ok := range accepted {
		if ok {
			count++
		}
	}

	assert.Equal(t, 10, count)
}

func TestBreakerRecovery(t *testing.T) {
	clock := &fakeClock{}

	var states []string

	b := NewBreaker(clock, 2, 2, time.Second, func(s string) { states = append(states, s) })
	for range 2 {
		done, ok := b.Acquire()
		require.True(t, ok)
		done(false)
	}

	_, ok := b.Acquire()
	require.False(t, ok)
	clock.advance(time.Second)

	done, ok := b.Acquire()
	require.True(t, ok)
	_, ok = b.Acquire()
	require.False(t, ok, "only one probe at a time")
	done(true)
	done, ok = b.Acquire()
	require.True(t, ok)
	done(true)
	assert.Equal(t, []string{openState, halfOpen, closedState}, states)
}

func TestBreakerFailedProbe(t *testing.T) {
	clock := &fakeClock{}

	var states []string

	b := NewBreaker(clock, 1, 1, time.Second, func(s string) { states = append(states, s) })
	done, ok := b.Acquire()
	require.True(t, ok)
	done(false)
	clock.advance(time.Second)

	done, ok = b.Acquire()
	require.True(t, ok)
	done(false)

	_, ok = b.Acquire()
	require.False(t, ok)
	assert.Equal(t, []string{openState, halfOpen, openState}, states)
}

func TestRetryAfterZero(t *testing.T) {
	clock := &fakeClock{}
	err := Do(context.Background(), clock, Backoff{Attempts: 2, Initial: time.Hour, Max: time.Hour, Multiplier: 2}, Retryable, func(context.Context) error { return &RetryError{Cause: assert.AnError, HasAfter: true} })
	require.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []time.Duration{0}, clock.waits)
}

func TestCancelledBucket(t *testing.T) {
	l := NewLimiter(&fakeClock{}, 10, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.False(t, l.Allow(ctx))
	require.True(t, l.Allow(context.Background()), "cancelled call must not consume a token")
}

func TestBreakerIgnoresLateResults(t *testing.T) {
	clock := &fakeClock{}
	b := NewBreaker(clock, 1, 1, time.Second, func(string) {})
	old, ok := b.Acquire()
	require.True(t, ok)
	failed, ok := b.Acquire()
	require.True(t, ok)
	failed(false)
	old(true)

	_, ok = b.Acquire()
	require.False(t, ok)
}
