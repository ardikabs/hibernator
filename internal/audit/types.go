/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package audit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sync/atomic"
	"time"
)

const (
	// SourceAPI identifies audit entries captured inside hibernator-api.
	SourceAPI = "api"
	// SourceKubernetes identifies audit entries captured via the Kubernetes admission webhook.
	SourceKubernetes = "kubernetes"

	// OutcomeAllowed indicates the operation was authorized and succeeded.
	OutcomeAllowed = "allowed"
	// OutcomeDenied indicates the operation was rejected by authorization or admission validation.
	OutcomeDenied = "denied"
	// OutcomeFailed indicates an authorized API mutation failed during execution.
	OutcomeFailed = "failed"

	// BackendMemory identifies the process-local ring-buffer audit store.
	BackendMemory = "memory"
	// BackendValkey identifies the Valkey-backed shared audit store.
	BackendValkey = "valkey"

	// DefaultMemoryCapacity is the default ring buffer size for MemoryStore.
	DefaultMemoryCapacity = 1000
	// DefaultValkeyCapacity is the default retained list length for ValkeyStore.
	DefaultValkeyCapacity = 10000
	// DefaultValkeyTTL is the default retention TTL for ValkeyStore.
	DefaultValkeyTTL = 30 * 24 * time.Hour
)

// Entry represents a single security/governance audit record across both API
// and direct Kubernetes admission write channels.
type Entry struct {
	ID           string    `json:"id"`
	Timestamp    time.Time `json:"timestamp"`
	Source       string    `json:"source"`
	Outcome      string    `json:"outcome"`
	Actor        string    `json:"actor"`
	ActorEmail   string    `json:"actorEmail,omitempty"`
	ActorGroups  []string  `json:"actorGroups,omitempty"`
	Action       string    `json:"action"`
	ResourceKind string    `json:"resourceKind,omitempty"`
	Namespace    string    `json:"namespace,omitempty"`
	Name         string    `json:"name,omitempty"`
	Summary      string    `json:"summary"`
	Reason       string    `json:"reason,omitempty"`
	HTTPMethod   string    `json:"httpMethod,omitempty"`
	HTTPPath     string    `json:"httpPath,omitempty"`
}

// Store persists bounded audit entries in newest-first order.
type Store interface {
	// Append records an audit entry (newest first). Best-effort from callers:
	// failures are logged and must never fail Kubernetes admission or API responses.
	Append(ctx context.Context, entry Entry) error

	// List returns retained entries in newest-first order (up to capacity).
	List(ctx context.Context) ([]Entry, error)

	// Backend reports "valkey" or "memory".
	Backend() string

	// Capacity returns the maximum retained entry count.
	Capacity() int

	// RetentionDays returns the configured TTL in days (30 for Valkey, 0 for in-memory).
	RetentionDays() int

	// Close releases any resources owned by the store.
	Close() error
}

var fallbackIDSeq atomic.Uint64

func generateEntryID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return "aud:" + hex.EncodeToString(buf[:])
	}
	seq := fallbackIDSeq.Add(1)
	return fmt.Sprintf("aud:%016x", uint64(time.Now().UnixNano())^seq)
}

func normalizeEntry(e Entry) Entry {
	if e.ID == "" {
		e.ID = generateEntryID()
	}
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now().UTC()
	} else {
		e.Timestamp = e.Timestamp.UTC()
	}
	if e.ActorGroups != nil {
		e.ActorGroups = slices.Clone(e.ActorGroups)
	}
	return e
}
