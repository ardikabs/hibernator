/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package notification

import (
	"context"
	"fmt"
	"sync"
	"time"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/notification/sink"
	"k8s.io/apimachinery/pkg/types"
)

// DeliveryResult reports the outcome of a single notification dispatch.
type DeliveryResult struct {
	// Identifiers derived from the original Request.

	// ID is the canonical sink-status key for this delivery.
	// It matches Request.ShortName() and is used to index
	// per-sink state inside HibernateNotification.Status.SinkStatuses.
	//
	// Format: <sink>|<namespace>/<plan>|<cycle>|<operation>
	ID string

	NotificationRef types.NamespacedName
	SinkName        string
	PlanNamespace   string
	PlanName        string
	CycleID         string
	Operation       string

	// Timestamp is when the dispatch completed.
	Timestamp time.Time

	// Success is true when the notification was delivered without error.
	Success bool

	// Error is the dispatch error, if any. Nil when Success is true.
	Error error

	// States carries sink-specific arbitrary key/value context emitted by sink
	// delivery implementations (for example thread identifiers).
	States map[string]string
}

// FromRequest pre-fills the identifier fields of a DeliveryResult from a Request.
func FromRequest(req Request) DeliveryResult {
	return DeliveryResult{
		ID:              req.ShortName(),
		NotificationRef: req.NotificationRef,
		SinkName:        req.SinkName,
		PlanNamespace:   req.Payload.Plan.Namespace,
		PlanName:        req.Payload.Plan.Name,
		CycleID:         req.Payload.CycleID,
		Operation:       req.Payload.Operation,
	}
}

// At sets the completion timestamp.
func (r DeliveryResult) At(t time.Time) DeliveryResult {
	r.Timestamp = t
	return r
}

// WithSuccess marks the result as succeeded.
func (r DeliveryResult) WithSuccess() DeliveryResult {
	r.Success = true
	return r
}

// WithError marks the result as failed and records the error.
func (r DeliveryResult) WithError(err error) DeliveryResult {
	r.Success = false
	r.Error = err
	return r
}

// WithOutcome sets both the success flag and the error in one call.
func (r DeliveryResult) WithOutcome(success bool, err error) DeliveryResult {
	r.Success = success
	r.Error = err
	return r
}

// WithStates attaches sink-specific state metadata.
func (r DeliveryResult) WithStates(states map[string]string) DeliveryResult {
	r.States = states
	return r
}

// DeliveryCallback is invoked after each dispatch attempt to report delivery
// results back to the lifecycle processor for status tracking.
type DeliveryCallback func(result DeliveryResult)

// Request represents a single notification request submitted by a hook closure.
// It contains all data needed by the dispatcher to resolve credentials, render
// the message, and send it to the sink.
type Request struct {
	// Payload carries the notification event data.
	Payload Payload

	// SinkName is the human-readable sink identifier (for logging).
	SinkName string

	// SinkType is the sink provider type (e.g., "slack", "telegram", "webhook").
	SinkType string

	// SecretRef references the Secret containing sink config.
	// If Key is empty, the dispatcher uses a default key.
	SecretRef hibernatorv1alpha1.ObjectKeyReference

	// TemplateRef optionally references a ConfigMap key for custom templates.
	// Nil means use the default template.
	TemplateRef *hibernatorv1alpha1.ObjectKeyReference

	// NotificationRef identifies the HibernateNotification that owns this request.
	// Used by the delivery callback to update per-sink status.
	NotificationRef types.NamespacedName
}

// ShortName returns the canonical sink-status key for this request.
//
// Format: <sink>|<namespace>/<plan>|<cycle>|<operation>
//
// This key is used to index per-sink delivery state inside
// HibernateNotification.Status.SinkStatuses.
func (r Request) ShortName() string {
	return fmt.Sprintf("%s|%s|%s|%s", r.SinkName, r.Payload.Plan.String(), r.Payload.CycleID, r.Payload.Operation)
}

// String returns a fully-qualified string that uniquely identifies this
// request across the entire cluster. It includes the notification reference
// so that two requests for the same sink/plan/cycle but different
// HibernateNotification objects do not collide.
//
// Format: <notification>|<sink>|<namespace>/<plan>|<cycle>|<operation>
func (r Request) String() string {
	return r.NotificationRef.String() + "|" + r.ShortName()
}

// Payload carries the notification event data passed to sinks for dispatch.
type Payload = sink.Payload

// TargetInfo holds execution state for a single target.
type TargetInfo = sink.TargetInfo

// TargetCost carries compact best-effort cost figures for a single target.
type TargetCost = sink.TargetCost

// PlanInfo carries plan metadata for the template context.
type PlanInfo = sink.PlanInfo

// ConnectorInfo carries resolved connector metadata for template rendering.
type ConnectorInfo = sink.ConnectorInfo

// CostSummary carries best-effort cost projection or cycle realization figures.
type CostSummary = sink.CostSummary

// Result carries the outcome of a sink Send operation, including any sink-specific metadata.
type Result = sink.SendResult

// Overflow is a concurrency-safe, unbounded spillover queue.
//
// It is designed as a companion to a bounded channel: when the channel is full,
// callers Append items here instead of blocking. A background drainer moves
// items from the Overflow back into the channel as capacity becomes available.
//
// All methods are safe for concurrent use. The Consume method uses a
// take-and-return pattern to process items outside the lock without
// positional-mismatch races.
type Overflow[T any] struct {
	mu    sync.Mutex
	items []T
}

// Append adds an item to the back of the overflow queue.
func (o *Overflow[T]) Append(item T) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.items = append(o.items, item)
}

// Set replaces the item at index i. Returns false if i is out of bounds.
func (o *Overflow[T]) Set(i int, v T) bool {
	o.mu.Lock()
	defer o.mu.Unlock()

	if i < 0 || i >= len(o.items) {
		return false
	}
	o.items[i] = v
	return true
}

// Snapshot returns a shallow copy of the current items.
// The caller owns the returned slice; mutations do not affect the queue.
func (o *Overflow[T]) Snapshot() []T {
	o.mu.Lock()
	defer o.mu.Unlock()

	cp := make([]T, len(o.items))
	copy(cp, o.items)
	return cp
}

// Len returns the number of items currently in the queue.
func (o *Overflow[T]) Len() int {
	o.mu.Lock()
	defer o.mu.Unlock()

	return len(o.items)
}

// Range calls fn for each item while holding the lock.
// Use for short, non-blocking callbacks only; for potentially blocking
// work prefer Consume.
func (o *Overflow[T]) Range(fn func(T)) {
	o.mu.Lock()
	defer o.mu.Unlock()

	for _, item := range o.items {
		fn(item)
	}
}

// Consume atomically takes ownership of items, processes them outside the lock,
// and prepends any unconsumed remainder back under the lock.
//
// fn is called for each item in order. If fn returns true the item is consumed
// and discarded. If fn returns false processing stops; that item and all remaining
// items are returned to the front of the queue (preserving order for the next call).
//
// Because items are extracted before fn runs, concurrent Append calls do not
// interfere with the consumed prefix — eliminating the positional-mismatch race
// that would occur with a snapshot-then-trim approach.
func (o *Overflow[T]) Consume(fn func(ctx context.Context, item T) bool) {
	// Step 1: atomically take all current items.
	o.mu.Lock()
	taken := o.items
	o.items = nil
	o.mu.Unlock()

	if len(taken) == 0 {
		return
	}

	// Hard limit: if processing all items takes longer than 5 seconds,
	// stop and return the remainder to the queue.
	//
	// TODO: context.Background() is intentional here — Consume
	// runs as a cleanup/timer callback that must not be cancelled by any parent
	// context. If the manager ever needs cooperative cancellation for graceful
	// shutdown, consider accepting a base context parameter.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Step 2: process outside lock — fn may block (e.g., channel send).
	// Panic safety: if fn panics mid-iteration, the deferred closure returns
	// every unprocessed item (from consumed onward) back to the queue so no
	// data is silently lost.
	consumed := 0
	defer func() {
		remainder := taken[consumed:]
		if len(remainder) > 0 {
			o.mu.Lock()
			o.items = append(remainder, o.items...)
			o.mu.Unlock()
		}
	}()

	for _, item := range taken {
		if ctx.Err() != nil {
			break
		}

		if !fn(ctx, item) {
			break
		}
		consumed++
	}
}

// Clear removes all items from the queue.
func (o *Overflow[T]) Clear() {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.items = nil
}
