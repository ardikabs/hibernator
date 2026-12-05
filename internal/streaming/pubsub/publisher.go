/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package pubsub

import (
	"context"
	"fmt"
	"time"
)

// EventType identifies the category of a streamed execution event.
type EventType string

const (
	// EventTypeLog represents a log entry emitted by a runner.
	EventTypeLog EventType = "log"
	// EventTypeProgress represents an execution progress update.
	EventTypeProgress EventType = "progress"
	// EventTypeCompletion represents the terminal completion report for an execution.
	EventTypeCompletion EventType = "completion"
)

// Event represents a streaming event published for an execution.
type Event struct {
	Type            EventType         `json:"type"`
	Namespace       string            `json:"namespace"`
	PlanName        string            `json:"planName"`
	TargetName      string            `json:"targetName"`
	ExecutionID     string            `json:"executionId"`
	Timestamp       time.Time         `json:"timestamp"`
	Level           string            `json:"level,omitempty"`
	Message         string            `json:"message,omitempty"`
	Fields          map[string]string `json:"fields,omitempty"`
	Phase           string            `json:"phase,omitempty"`
	ProgressPercent int32             `json:"progressPercent,omitempty"`
	Success         *bool             `json:"success,omitempty"`
	Error           string            `json:"error,omitempty"`
}

// ChannelForExecution returns the pub/sub channel name for a plan execution.
func ChannelForExecution(namespace, plan, executionID string) string {
	return fmt.Sprintf("hibernator:exec:%s:%s:%s", namespace, plan, executionID)
}

// Publisher publishes execution streaming events to a pub/sub backend.
// Implementations must be non-blocking and safe for concurrent use.
type Publisher interface {
	Publish(ctx context.Context, channel string, event Event)
	Close() error
}

// NoopPublisher is a Publisher that discards all events without side effects.
type NoopPublisher struct{}

var _ Publisher = NoopPublisher{}

// Publish implements Publisher by discarding the event.
func (NoopPublisher) Publish(context.Context, string, Event) {}

// Close implements Publisher as a no-op.
func (NoopPublisher) Close() error { return nil }
