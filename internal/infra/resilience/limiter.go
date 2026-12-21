package resilience

import (
	"context"
	"math"
	"sync"
	"time"
)

// Limiter is a shared token bucket. Exhaustion rejects immediately, leaving workers free.
type Limiter struct {
	mu          sync.Mutex
	clock       Clock
	rps, tokens float64
	burst       int
	last        time.Time
}

func NewLimiter(clock Clock, rps float64, burst int) *Limiter {
	return &Limiter{clock: clock, rps: rps, burst: burst, tokens: float64(burst), last: clock.Now()}
}

func (l *Limiter) Allow(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.clock.Now()
	l.tokens = math.Min(float64(l.burst), l.tokens+math.Max(0, now.Sub(l.last).Seconds())*l.rps)

	l.last = now
	if l.tokens < 1 {
		return false
	}

	l.tokens--

	return true
}
