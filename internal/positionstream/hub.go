// Package positionstream distributes committed positions to bounded subscribers.
package positionstream

import (
	"errors"
	"sync"

	"github.com/google/uuid"

	positions "github.com/n1ckerr0r/avito-labs/internal/usecase/trip/positions"
)

var (
	ErrSlow    = errors.New("position subscriber is too slow")
	ErrStopped = errors.New("position streaming is stopped")
)

type Subscription struct {
	Updates chan positions.Position
	Done    chan struct{}
	err     error
}
type Hub struct {
	mu          sync.Mutex
	subscribers map[uuid.UUID]map[*Subscription]struct{}
	capacity    int
	stopped     bool
}

func New(capacity int) *Hub {
	if capacity < 1 {
		capacity = 1
	}

	return &Hub{subscribers: make(map[uuid.UUID]map[*Subscription]struct{}), capacity: capacity}
}

func (h *Hub) Subscribe(id uuid.UUID) (*Subscription, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()

	s := &Subscription{Updates: make(chan positions.Position, h.capacity), Done: make(chan struct{})}
	if h.stopped {
		s.err = ErrStopped
		close(s.Done)
	} else {
		if h.subscribers[id] == nil {
			h.subscribers[id] = make(map[*Subscription]struct{})
		}

		h.subscribers[id][s] = struct{}{}
	}

	return s, func() { h.remove(id, s, nil) }
}

func (h *Hub) remove(id uuid.UUID, s *Subscription, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.removeLocked(id, s, err)
}

func (h *Hub) removeLocked(id uuid.UUID, s *Subscription, err error) {
	if _, ok := h.subscribers[id][s]; !ok {
		return
	}

	delete(h.subscribers[id], s)

	if len(h.subscribers[id]) == 0 {
		delete(h.subscribers, id)
	}

	s.err = err
	close(s.Done)
}

func (h *Hub) Err(s *Subscription) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	return s.err
}

func (h *Hub) Publish(p positions.Position) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for s := range h.subscribers[p.TripID] {
		select {
		case s.Updates <- p:
		default:
			h.removeLocked(p.TripID, s, ErrSlow)
		}
	}
}

func (h *Hub) Finish(id uuid.UUID) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for s := range h.subscribers[id] {
		h.removeLocked(id, s, nil)
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.stopped = true
	for id, group := range h.subscribers {
		for s := range group {
			h.removeLocked(id, s, ErrStopped)
		}
	}
}
