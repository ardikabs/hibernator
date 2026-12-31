/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"github.com/valkey-io/valkey-go"
)

const (
	valkeyAuditEntriesKey = "hibernator:audit:entries"

	defaultAsyncBufferSize    = 256
	defaultAsyncAppendTimeout = 2 * time.Second
)

// MemoryStore is a thread-safe in-process audit Store backed by a ring buffer.
type MemoryStore struct {
	mu       sync.RWMutex
	capacity int
	buf      []Entry
	head     int
	count    int
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore constructs a MemoryStore with the given capacity.
// Non-positive capacity defaults to DefaultMemoryCapacity.
func NewMemoryStore(capacity int) *MemoryStore {
	if capacity <= 0 {
		capacity = DefaultMemoryCapacity
	}
	return &MemoryStore{
		capacity: capacity,
		buf:      make([]Entry, capacity),
	}
}

func (s *MemoryStore) Backend() string    { return BackendMemory }
func (s *MemoryStore) Capacity() int      { return s.capacity }
func (s *MemoryStore) RetentionDays() int { return 0 }
func (s *MemoryStore) Close() error       { return nil }

func (s *MemoryStore) Append(_ context.Context, entry Entry) error {
	normalized := normalizeEntry(entry)
	s.mu.Lock()
	defer s.mu.Unlock()

	s.buf[s.head] = normalized
	s.head = (s.head + 1) % s.capacity
	if s.count < s.capacity {
		s.count++
	}
	return nil
}

func (s *MemoryStore) List(_ context.Context) ([]Entry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Entry, 0, s.count)
	for i := range s.count {
		idx := (s.head - 1 - i + s.capacity) % s.capacity
		e := s.buf[idx]
		if e.ActorGroups != nil {
			e.ActorGroups = slices.Clone(e.ActorGroups)
		}
		out = append(out, e)
	}
	return out, nil
}

// ValkeyStore implements Store on top of a shared valkey.Client.
type ValkeyStore struct {
	client     valkey.Client
	ownsClient bool
	capacity   int
	ttl        time.Duration
}

var _ Store = (*ValkeyStore)(nil)

// NewValkeyStore creates a ValkeyStore sharing an existing valkey.Client.
// The caller retains ownership of client and is responsible for closing it.
func NewValkeyStore(client valkey.Client) (*ValkeyStore, error) {
	return newValkeyStore(client, DefaultValkeyCapacity, DefaultValkeyTTL)
}

func newValkeyStore(client valkey.Client, capacity int, ttl time.Duration) (*ValkeyStore, error) {
	if client == nil {
		return nil, errors.New("valkey client must not be nil")
	}
	if capacity <= 0 {
		capacity = DefaultValkeyCapacity
	}
	if ttl <= 0 {
		ttl = DefaultValkeyTTL
	}
	return &ValkeyStore{
		client:     client,
		ownsClient: false,
		capacity:   capacity,
		ttl:        ttl,
	}, nil
}

func (s *ValkeyStore) Backend() string    { return BackendValkey }
func (s *ValkeyStore) Capacity() int      { return s.capacity }
func (s *ValkeyStore) RetentionDays() int { return int(s.ttl / (24 * time.Hour)) }

func (s *ValkeyStore) Close() error {
	if s.ownsClient && s.client != nil {
		s.client.Close()
	}
	return nil
}

func (s *ValkeyStore) Append(ctx context.Context, entry Entry) error {
	normalized := normalizeEntry(entry)
	payload, err := json.Marshal(normalized)
	if err != nil {
		return fmt.Errorf("marshal audit entry: %w", err)
	}

	if err := s.client.Do(ctx,
		s.client.B().Lpush().Key(valkeyAuditEntriesKey).Element(valkey.BinaryString(payload)).Build(),
	).Error(); err != nil {
		return fmt.Errorf("audit lpush: %w", err)
	}

	if err := s.client.Do(ctx,
		s.client.B().Ltrim().Key(valkeyAuditEntriesKey).Start(0).Stop(int64(s.capacity-1)).Build(),
	).Error(); err != nil {
		return fmt.Errorf("audit ltrim: %w", err)
	}

	if err := s.client.Do(ctx,
		s.client.B().Expire().Key(valkeyAuditEntriesKey).Seconds(int64(s.ttl.Seconds())).Build(),
	).Error(); err != nil {
		return fmt.Errorf("audit expire: %w", err)
	}

	return nil
}

func (s *ValkeyStore) List(ctx context.Context) ([]Entry, error) {
	res := s.client.Do(ctx,
		s.client.B().Lrange().Key(valkeyAuditEntriesKey).Start(0).Stop(int64(s.capacity-1)).Build(),
	)
	if err := res.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return []Entry{}, nil
		}
		return nil, fmt.Errorf("audit lrange: %w", err)
	}

	rawItems, err := res.AsStrSlice()
	if err != nil {
		return nil, fmt.Errorf("decode audit list: %w", err)
	}

	out := make([]Entry, 0, len(rawItems))
	for _, raw := range rawItems {
		var entry Entry
		if err := json.Unmarshal([]byte(raw), &entry); err != nil {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

// AsyncRecorder wraps a Store with a bounded non-blocking channel and a single
// background worker goroutine so latency-sensitive paths (such as Kubernetes
// admission webhooks) can never block or fail on audit persistence.
type AsyncRecorder struct {
	store         Store
	log           logr.Logger
	appendTimeout time.Duration

	mu     sync.RWMutex
	closed bool
	ch     chan Entry

	workerCancel context.CancelFunc
	done         chan struct{}
}

// NewAsyncRecorder creates an AsyncRecorder with a 256-entry buffer and a 2s
// per-append timeout. Returns nil if store is nil.
func NewAsyncRecorder(store Store, log logr.Logger) *AsyncRecorder {
	return newAsyncRecorder(store, log, defaultAsyncBufferSize, defaultAsyncAppendTimeout)
}

func newAsyncRecorder(store Store, log logr.Logger, bufferSize int, appendTimeout time.Duration) *AsyncRecorder {
	if store == nil {
		return nil
	}
	if log.GetSink() == nil {
		log = logr.Discard()
	}
	if bufferSize <= 0 {
		bufferSize = defaultAsyncBufferSize
	}
	if appendTimeout <= 0 {
		appendTimeout = defaultAsyncAppendTimeout
	}

	workerCtx, workerCancel := context.WithCancel(context.Background())
	r := &AsyncRecorder{
		store:         store,
		log:           log,
		appendTimeout: appendTimeout,
		ch:            make(chan Entry, bufferSize),
		workerCancel:  workerCancel,
		done:          make(chan struct{}),
	}
	go r.run(workerCtx)
	return r
}

func (r *AsyncRecorder) run(workerCtx context.Context) {
	defer close(r.done)
	for entry := range r.ch {
		if workerCtx.Err() != nil {
			return
		}
		appendCtx, cancel := context.WithTimeout(workerCtx, r.appendTimeout)
		if err := r.store.Append(appendCtx, entry); err != nil {
			r.log.Error(err, "failed to persist async audit entry",
				"id", entry.ID, "action", entry.Action, "namespace", entry.Namespace, "name", entry.Name)
		}
		cancel()
	}
}

// Record enqueues entry for asynchronous persistence without blocking.
// If the buffer is full or the recorder is closed, the entry is dropped with a warning log.
func (r *AsyncRecorder) Record(entry Entry) {
	if r == nil {
		return
	}
	normalized := normalizeEntry(entry)

	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return
	}

	select {
	case r.ch <- normalized:
	default:
		r.log.Info("audit async recorder buffer full; dropping entry",
			"id", normalized.ID,
			"source", normalized.Source,
			"action", normalized.Action,
			"namespace", normalized.Namespace,
			"name", normalized.Name,
		)
	}
}

// Close stops accepting new entries and drains all queued entries until either
// the queue is empty or ctx expires. When ctx expires first, the in-flight
// append is cancelled and Close waits for the worker goroutine to exit cleanly.
func (r *AsyncRecorder) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	close(r.ch)
	r.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-r.done:
		r.workerCancel()
		return nil
	case <-ctx.Done():
		r.workerCancel()
		<-r.done
		return ctx.Err()
	}
}
