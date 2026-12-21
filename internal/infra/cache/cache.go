// Package cache provides a sharded TTL/LRU trip cache with per-key request coalescing.
//
//go:generate go tool mockgen -source=cache.go -destination=mocks_test.go -package=cache
package cache

import (
	"container/list"
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/n1ckerr0r/avito-labs/internal/model"
)

type entry struct {
	id      uuid.UUID
	trip    model.Trip
	expires time.Time
}
type flight struct {
	done chan struct{}
	trip model.Trip
	err  error
}
type shard struct {
	mu       sync.Mutex
	entries  map[uuid.UUID]*list.Element
	lru      *list.List
	flights  map[uuid.UUID]*flight
	capacity int
	version  uint64
}
type Repository interface {
	Get(context.Context, uuid.UUID) (model.Trip, error)
}
type Cache struct {
	repo                Repository
	shards              []shard
	ttl                 time.Duration
	now                 func() time.Time
	requests, evictions metric.Int64Counter
	size                metric.Int64UpDownCounter
}

func New(repo Repository, count, capacity int, ttl time.Duration, now func() time.Time, meter metric.Meter) (*Cache, error) {
	if count < 1 || capacity < count || ttl <= 0 {
		return nil, fmt.Errorf("cache shards and TTL must be positive; capacity must cover all shards")
	}

	requests, err := meter.Int64Counter("tripgo.cache.requests")
	if err != nil {
		return nil, err
	}

	evictions, err := meter.Int64Counter("tripgo.cache.evictions")
	if err != nil {
		return nil, err
	}

	size, err := meter.Int64UpDownCounter("tripgo.cache.size")
	if err != nil {
		return nil, err
	}

	c := &Cache{repo: repo, shards: make([]shard, count), ttl: ttl, now: now, requests: requests, evictions: evictions, size: size}
	for i := range c.shards {
		limit := capacity / count
		if i < capacity%count {
			limit++
		}

		c.shards[i] = shard{entries: make(map[uuid.UUID]*list.Element), lru: list.New(), flights: make(map[uuid.UUID]*flight), capacity: limit}
	}

	return c, nil
}

func clone(t model.Trip) model.Trip {
	if t.FinishedAt != nil {
		at := *t.FinishedAt
		t.FinishedAt = &at
	}

	if t.LastPositionAt != nil {
		at := *t.LastPositionAt
		t.LastPositionAt = &at
	}

	return t
}

func (c *Cache) bucket(id uuid.UUID) *shard {
	var hash uint64
	for _, b := range id {
		hash = hash*31 + uint64(b)
	}

	return &c.shards[hash%uint64(len(c.shards))]
}

func (c *Cache) remove(ctx context.Context, s *shard, e *list.Element, reason string) {
	delete(s.entries, e.Value.(entry).id)
	s.lru.Remove(e)
	c.size.Add(ctx, -1)
	c.evictions.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func (c *Cache) Get(ctx context.Context, id uuid.UUID) (model.Trip, error) {
	s := c.bucket(id)
	s.mu.Lock()
	if e := s.entries[id]; e != nil {
		item := e.Value.(entry)
		if c.now().Before(item.expires) {
			s.lru.MoveToFront(e)
			s.mu.Unlock()
			c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "hit")))

			return clone(item.trip), nil
		}

		c.remove(ctx, s, e, "expired")
	}

	c.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "miss")))

	if f := s.flights[id]; f != nil {
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return model.Trip{}, ctx.Err()
		case <-f.done:
			return clone(f.trip), f.err
		}
	}

	f := &flight{done: make(chan struct{})}
	s.flights[id] = f
	version := s.version
	s.mu.Unlock()

	t, err := c.repo.Get(ctx, id)

	s.mu.Lock()

	f.trip, f.err = clone(t), err
	if version == s.version && err == nil && s.capacity > 0 {
		e := s.lru.PushFront(entry{id: id, trip: clone(t), expires: c.now().Add(c.ttl)})
		s.entries[id] = e

		c.size.Add(ctx, 1)

		if s.lru.Len() > s.capacity {
			c.remove(ctx, s, s.lru.Back(), "capacity")
		}
	}

	if s.flights[id] == f {
		delete(s.flights, id)
	}

	close(f.done)
	s.mu.Unlock()

	return clone(t), err
}

// Clear invalidates all shards after a committed write, including in-flight loads.
// Conservative invalidation covers nested Kafka command transactions as well.
func (c *Cache) Clear(ctx context.Context) {
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		s.version++

		s.flights = make(map[uuid.UUID]*flight)
		for e := s.lru.Back(); e != nil; e = s.lru.Back() {
			c.remove(ctx, s, e, "invalidated")
		}
		s.mu.Unlock()
	}
}

func (c *Cache) Sweep(ctx context.Context) {
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		for _, e := range s.entries {
			if !c.now().Before(e.Value.(entry).expires) {
				c.remove(ctx, s, e, "expired")
			}
		}
		s.mu.Unlock()
	}
}

func (c *Cache) Run(ctx context.Context) {
	ticker := time.NewTicker(c.ttl)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.Sweep(ctx)
		}
	}
}
