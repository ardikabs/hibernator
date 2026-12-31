/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"

	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

const (
	defaultActivityCapacity  = 200
	defaultActivityDedupeTTL = 60 * time.Second
	defaultActivityValkeyTTL = 7 * 24 * time.Hour

	valkeyActivityEventsKey   = "hibernator:activity:events"
	valkeyActivityDedupeSpace = "hibernator:activity:dedupe"
	valkeyActivitySeedLockKey = "hibernator:activity:seed-lock"
	valkeyActivitySeedLockTTL = 30 * time.Second
)

// ActivityStore persists recent fleet activity events with bounded retention
// and short-window deduplication across API write handlers and informer replicas.
type ActivityStore interface {
	// Record persists ev if dedupeKey has not been seen within the dedupe window.
	// Returns inserted=true when newly stored (caller should publish to StreamBus).
	Record(ctx context.Context, ev v1.ActivityEvent, dedupeKey string) (inserted bool, err error)

	// Seed populates initial events only if the store is currently empty.
	// Events must be ordered oldest to newest; seeded events are never broadcast over SSE.
	Seed(ctx context.Context, events []v1.ActivityEvent) error

	// List returns all retained events in newest-first order (up to capacity).
	List(ctx context.Context) ([]v1.ActivityEvent, error)

	// Capacity returns the configured maximum retention count.
	Capacity() int

	// Enabled reports whether the store is backed by a shared external backend (Valkey).
	Enabled() bool

	// Close releases any resources owned by the store.
	Close() error
}

// MemoryActivityStore is a thread-safe in-process ActivityStore backed by a ring buffer.
type MemoryActivityStore struct {
	mu        sync.RWMutex
	capacity  int
	dedupeTTL time.Duration
	now       func() time.Time

	buf    []v1.ActivityEvent
	head   int
	count  int
	dedupe map[string]time.Time
}

var _ ActivityStore = (*MemoryActivityStore)(nil)

// NewMemoryActivityStore constructs a MemoryActivityStore with the given capacity.
// Non-positive capacity defaults to defaultActivityCapacity.
func NewMemoryActivityStore(capacity int) *MemoryActivityStore {
	if capacity <= 0 {
		capacity = defaultActivityCapacity
	}
	return &MemoryActivityStore{
		capacity:  capacity,
		dedupeTTL: defaultActivityDedupeTTL,
		now:       time.Now,
		buf:       make([]v1.ActivityEvent, capacity),
		dedupe:    make(map[string]time.Time),
	}
}

func (s *MemoryActivityStore) Capacity() int { return s.capacity }
func (s *MemoryActivityStore) Enabled() bool { return false }
func (s *MemoryActivityStore) Close() error  { return nil }

func (s *MemoryActivityStore) Record(_ context.Context, ev v1.ActivityEvent, dedupeKey string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	for k, exp := range s.dedupe {
		if !now.Before(exp) {
			delete(s.dedupe, k)
		}
	}

	if dedupeKey != "" {
		if exp, exists := s.dedupe[dedupeKey]; exists && now.Before(exp) {
			return false, nil
		}
		s.dedupe[dedupeKey] = now.Add(s.dedupeTTL)
	}

	s.pushLocked(ev)
	return true, nil
}

func (s *MemoryActivityStore) Seed(_ context.Context, events []v1.ActivityEvent) error {
	if len(events) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.count > 0 {
		return nil
	}
	if len(events) > s.capacity {
		events = events[len(events)-s.capacity:]
	}
	for _, ev := range events {
		s.pushLocked(ev)
	}
	return nil
}

func (s *MemoryActivityStore) List(_ context.Context) ([]v1.ActivityEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]v1.ActivityEvent, 0, s.count)
	for i := range s.count {
		idx := (s.head - 1 - i + s.capacity) % s.capacity
		out = append(out, s.buf[idx])
	}
	return out, nil
}

func (s *MemoryActivityStore) pushLocked(ev v1.ActivityEvent) {
	s.buf[s.head] = ev
	s.head = (s.head + 1) % s.capacity
	if s.count < s.capacity {
		s.count++
	}
}

// ValkeyActivityStore implements ActivityStore on top of a shared valkey.Client.
type ValkeyActivityStore struct {
	client     valkey.Client
	ownsClient bool
	capacity   int
	dedupeTTL  time.Duration
	ttl        time.Duration
}

var _ ActivityStore = (*ValkeyActivityStore)(nil)

// NewValkeyActivityStore creates a ValkeyActivityStore sharing an existing valkey.Client.
// The caller retains ownership of client and is responsible for closing it.
func NewValkeyActivityStore(client valkey.Client) (*ValkeyActivityStore, error) {
	return newValkeyActivityStore(client, defaultActivityCapacity)
}

func newValkeyActivityStore(client valkey.Client, capacity int) (*ValkeyActivityStore, error) {
	if client == nil {
		return nil, errors.New("valkey client must not be nil")
	}
	if capacity <= 0 {
		capacity = defaultActivityCapacity
	}
	return &ValkeyActivityStore{
		client:     client,
		ownsClient: false,
		capacity:   capacity,
		dedupeTTL:  defaultActivityDedupeTTL,
		ttl:        defaultActivityValkeyTTL,
	}, nil
}

func (s *ValkeyActivityStore) Capacity() int { return s.capacity }
func (s *ValkeyActivityStore) Enabled() bool { return true }

func (s *ValkeyActivityStore) Close() error {
	if s.ownsClient && s.client != nil {
		s.client.Close()
	}
	return nil
}

func (s *ValkeyActivityStore) Record(ctx context.Context, ev v1.ActivityEvent, dedupeKey string) (bool, error) {
	payload, err := json.Marshal(ev)
	if err != nil {
		return false, fmt.Errorf("marshal activity event: %w", err)
	}

	var valkeyDedupeKey string
	if dedupeKey != "" {
		valkeyDedupeKey = valkeyActivityDedupeKey(dedupeKey)
		res := s.client.Do(ctx,
			s.client.B().Set().Key(valkeyDedupeKey).Value("1").Nx().Ex(s.dedupeTTL).Build(),
		)
		if err := res.Error(); err != nil {
			if valkey.IsValkeyNil(err) {
				return false, nil
			}
			return false, fmt.Errorf("activity dedupe set: %w", err)
		}
	}

	if err := s.client.Do(ctx,
		s.client.B().Lpush().Key(valkeyActivityEventsKey).Element(valkey.BinaryString(payload)).Build(),
	).Error(); err != nil {
		if valkeyDedupeKey != "" {
			delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			_ = s.client.Do(delCtx, s.client.B().Del().Key(valkeyDedupeKey).Build()).Error()
			cancel()
		}
		return false, fmt.Errorf("activity lpush: %w", err)
	}

	if err := s.client.Do(ctx,
		s.client.B().Ltrim().Key(valkeyActivityEventsKey).Start(0).Stop(int64(s.capacity-1)).Build(),
	).Error(); err != nil {
		return true, fmt.Errorf("activity ltrim: %w", err)
	}

	if err := s.client.Do(ctx,
		s.client.B().Expire().Key(valkeyActivityEventsKey).Seconds(int64(s.ttl.Seconds())).Build(),
	).Error(); err != nil {
		return true, fmt.Errorf("activity expire: %w", err)
	}

	return true, nil
}

func (s *ValkeyActivityStore) Seed(ctx context.Context, events []v1.ActivityEvent) error {
	if len(events) == 0 {
		return nil
	}

	// Fast path: skip acquiring the seed lock when Valkey already holds events.
	length, err := s.client.Do(ctx, s.client.B().Llen().Key(valkeyActivityEventsKey).Build()).AsInt64()
	if err != nil {
		return fmt.Errorf("activity seed llen: %w", err)
	}
	if length > 0 {
		return nil
	}

	// Acquire short-lived startup lock so only one replica seeds an empty Valkey instance.
	lockRes := s.client.Do(ctx,
		s.client.B().Set().Key(valkeyActivitySeedLockKey).Value("1").Nx().Ex(valkeyActivitySeedLockTTL).Build(),
	)
	if err := lockRes.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return nil
		}
		return fmt.Errorf("activity seed lock: %w", err)
	}
	defer func() {
		delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		_ = s.client.Do(delCtx, s.client.B().Del().Key(valkeyActivitySeedLockKey).Build()).Error()
		cancel()
	}()

	// Re-check list length under the lock in case another replica finished just before us.
	length, err = s.client.Do(ctx, s.client.B().Llen().Key(valkeyActivityEventsKey).Build()).AsInt64()
	if err != nil {
		return fmt.Errorf("activity seed re-check llen: %w", err)
	}
	if length > 0 {
		return nil
	}

	if len(events) > s.capacity {
		events = events[len(events)-s.capacity:]
	}

	elements := make([]string, 0, len(events))
	for i := len(events) - 1; i >= 0; i-- {
		payload, err := json.Marshal(events[i])
		if err != nil {
			return fmt.Errorf("marshal seeded activity event: %w", err)
		}
		elements = append(elements, valkey.BinaryString(payload))
	}

	// RPUSH appends newest-to-oldest elements at the tail so any concurrent live
	// Record (LPUSH) stays at index 0 and is never evicted by LTRIM.
	if err := s.client.Do(ctx,
		s.client.B().Rpush().Key(valkeyActivityEventsKey).Element(elements...).Build(),
	).Error(); err != nil {
		return fmt.Errorf("activity seed rpush: %w", err)
	}

	if err := s.client.Do(ctx,
		s.client.B().Ltrim().Key(valkeyActivityEventsKey).Start(0).Stop(int64(s.capacity-1)).Build(),
	).Error(); err != nil {
		return fmt.Errorf("activity seed ltrim: %w", err)
	}

	if err := s.client.Do(ctx,
		s.client.B().Expire().Key(valkeyActivityEventsKey).Seconds(int64(s.ttl.Seconds())).Build(),
	).Error(); err != nil {
		return fmt.Errorf("activity seed expire: %w", err)
	}

	return nil
}

func (s *ValkeyActivityStore) List(ctx context.Context) ([]v1.ActivityEvent, error) {
	res := s.client.Do(ctx,
		s.client.B().Lrange().Key(valkeyActivityEventsKey).Start(0).Stop(int64(s.capacity-1)).Build(),
	)
	if err := res.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return []v1.ActivityEvent{}, nil
		}
		return nil, fmt.Errorf("activity lrange: %w", err)
	}

	rawItems, err := res.AsStrSlice()
	if err != nil {
		return nil, fmt.Errorf("decode activity list: %w", err)
	}

	out := make([]v1.ActivityEvent, 0, len(rawItems))
	for _, raw := range rawItems {
		var ev v1.ActivityEvent
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			continue
		}
		out = append(out, ev)
	}
	return out, nil
}

func valkeyActivityDedupeKey(dedupeKey string) string {
	sum := sha256.Sum256([]byte(dedupeKey))
	return valkeyActivityDedupeSpace + ":" + hex.EncodeToString(sum[:])
}
