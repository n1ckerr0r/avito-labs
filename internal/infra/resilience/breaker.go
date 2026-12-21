package resilience

import (
	"sync"
	"time"
)

const (
	halfOpen    = "half-open"
	openState   = "open"
	closedState = "closed"
)

type Breaker struct {
	mu                   sync.Mutex
	clock                Clock
	threshold, successes int
	pause                time.Duration
	state                string
	failures, passed     int
	opened               time.Time
	probe                bool
	generation           uint64
	transition           func(string)
}

func NewBreaker(clock Clock, threshold, successes int, pause time.Duration, transition func(string)) *Breaker {
	return &Breaker{clock: clock, threshold: threshold, successes: successes, pause: pause, state: closedState, transition: transition}
}

func (b *Breaker) set(state string) {
	b.state = state
	b.generation++

	b.failures, b.passed, b.probe = 0, 0, false
	if state == openState {
		b.opened = b.clock.Now()
	}

	b.transition(state)
}

// Acquire returns an outcome callback tied to the current generation.
// Late results from a previous state cannot close a newly opened circuit.
func (b *Breaker) Acquire() (func(bool), bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state == openState {
		if b.clock.Now().Sub(b.opened) < b.pause {
			return nil, false
		}

		b.set(halfOpen)
	}

	if b.state == halfOpen && b.probe {
		return nil, false
	}

	b.probe = b.state == halfOpen
	generation := b.generation

	return func(success bool) { b.complete(generation, success) }, true
}

func (b *Breaker) complete(generation uint64, success bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if generation != b.generation {
		return
	}

	b.probe = false
	if !success {
		b.failures++
		if b.state == halfOpen || b.failures >= b.threshold {
			b.set(openState)
		}

		return
	}

	b.failures = 0
	if b.state == halfOpen {
		b.passed++
		if b.passed >= b.successes {
			b.set(closedState)
		}
	}
}
