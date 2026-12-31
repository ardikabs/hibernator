/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"github.com/valkey-io/valkey-go"
	"k8s.io/utils/ptr"

	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/streaming/pubsub"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const (
	fleetEventsChannel       = "hibernator:fleet:events"
	defaultStreamBufferSize  = 64
	defaultKeepAliveInterval = 15 * time.Second
)

// StreamBus distributes fleet delta events and execution log/progress events to SSE subscribers.
type StreamBus interface {
	PublishFleetEvent(ctx context.Context, ev v1.FleetStreamEvent) error
	SubscribeFleetEvents(ctx context.Context) (<-chan v1.FleetStreamEvent, error)
	SubscribeExecutionLogs(ctx context.Context, namespace, plan, executionID string) (<-chan v1.ExecutionStreamEvent, error)
	Ping(ctx context.Context) error
	Enabled() bool
	Close() error
}

// MemoryStreamBus is a thread-safe in-process StreamBus for tests and single-instance dev mode.
type MemoryStreamBus struct {
	mu       sync.RWMutex
	closed   bool
	fleetSub map[uint64]chan v1.FleetStreamEvent
	execSub  map[string]map[uint64]chan v1.ExecutionStreamEvent
	nextID   uint64
}

var _ StreamBus = (*MemoryStreamBus)(nil)

// NewMemoryStreamBus creates an in-process StreamBus.
func NewMemoryStreamBus() *MemoryStreamBus {
	return &MemoryStreamBus{
		fleetSub: make(map[uint64]chan v1.FleetStreamEvent),
		execSub:  make(map[string]map[uint64]chan v1.ExecutionStreamEvent),
	}
}

func (b *MemoryStreamBus) Enabled() bool              { return false }
func (b *MemoryStreamBus) Ping(context.Context) error { return nil }
func (b *MemoryStreamBus) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	for id, ch := range b.fleetSub {
		close(ch)
		delete(b.fleetSub, id)
	}
	for channel, subs := range b.execSub {
		for id, ch := range subs {
			close(ch)
			delete(subs, id)
		}
		delete(b.execSub, channel)
	}
	return nil
}

func (b *MemoryStreamBus) PublishFleetEvent(_ context.Context, ev v1.FleetStreamEvent) error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return nil
	}
	for _, ch := range b.fleetSub {
		select {
		case ch <- ev:
		default:
		}
	}
	return nil
}

// PublishExecutionEvent publishes an execution log/progress event to matching subscribers.
func (b *MemoryStreamBus) PublishExecutionEvent(namespace, plan, executionID string, ev v1.ExecutionStreamEvent) {
	b.publishExecution(pubsub.ChannelForExecution(namespace, plan, executionID), ev)
}

func (b *MemoryStreamBus) publishExecution(channel string, ev v1.ExecutionStreamEvent) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for _, ch := range b.execSub[channel] {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (b *MemoryStreamBus) SubscribeFleetEvents(ctx context.Context) (<-chan v1.FleetStreamEvent, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		ch := make(chan v1.FleetStreamEvent)
		close(ch)
		return ch, nil
	}
	b.nextID++
	id := b.nextID
	ch := make(chan v1.FleetStreamEvent, defaultStreamBufferSize)
	b.fleetSub[id] = ch

	go func() {
		<-ctx.Done()
		b.mu.Lock()
		defer b.mu.Unlock()
		if existing, ok := b.fleetSub[id]; ok {
			delete(b.fleetSub, id)
			close(existing)
		}
	}()

	return ch, nil
}

func (b *MemoryStreamBus) SubscribeExecutionLogs(ctx context.Context, namespace, plan, executionID string) (<-chan v1.ExecutionStreamEvent, error) {
	channel := pubsub.ChannelForExecution(namespace, plan, executionID)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		ch := make(chan v1.ExecutionStreamEvent)
		close(ch)
		return ch, nil
	}
	b.nextID++
	id := b.nextID
	ch := make(chan v1.ExecutionStreamEvent, defaultStreamBufferSize)
	if b.execSub[channel] == nil {
		b.execSub[channel] = make(map[uint64]chan v1.ExecutionStreamEvent)
	}
	b.execSub[channel][id] = ch

	go func() {
		<-ctx.Done()
		b.mu.Lock()
		defer b.mu.Unlock()
		if subs := b.execSub[channel]; subs != nil {
			if existing, ok := subs[id]; ok {
				delete(subs, id)
				close(existing)
			}
			if len(subs) == 0 {
				delete(b.execSub, channel)
			}
		}
	}()

	return ch, nil
}

// memoryBusPublisher lets the controller's runner streaming server feed a
// MemoryStreamBus directly. With --enable-api-server and no Valkey both halves
// share one process, so this replaces the pub/sub hop that would otherwise carry live
// logs from runners to SSE subscribers.
type memoryBusPublisher struct {
	bus *MemoryStreamBus
}

var _ pubsub.Publisher = memoryBusPublisher{}

// NewMemoryBusPublisher returns a pubsub.Publisher that delivers execution
// events to bus subscribers in-process. The caller keeps ownership of bus.
func NewMemoryBusPublisher(bus *MemoryStreamBus) pubsub.Publisher {
	return memoryBusPublisher{bus: bus}
}

// Publish never blocks: MemoryStreamBus drops events for subscribers whose buffer is full.
func (p memoryBusPublisher) Publish(_ context.Context, channel string, event pubsub.Event) {
	p.bus.publishExecution(channel, executionStreamEventFromPubSub(event))
}

// Close is a no-op because the API backends own and close the bus.
func (memoryBusPublisher) Close() error { return nil }

const (
	fleetResubscribeMinDelay = time.Second
	fleetResubscribeMaxDelay = 30 * time.Second

	// fleetDedupeWindow bounds how long a delivered change is remembered. Replicas
	// observe a write within moments of each other, so this only has to outlast
	// informer lag, not an object's whole history.
	fleetDedupeWindow = 30 * time.Second
)

// ValkeyStreamBus implements StreamBus via Valkey Pub/Sub channels.
//
// Every SSE client watches the same fleet channel, so one Valkey subscription
// per bus feeds them all instead of one per browser tab. Execution log
// channels stay per-client because each is keyed by a single execution.
type ValkeyStreamBus struct {
	client     valkey.Client
	ownsClient bool
	log        logr.Logger

	// ctx bounds the shared fleet subscriber; Close cancels it.
	ctx    context.Context
	cancel context.CancelFunc

	retryMinDelay time.Duration
	retryMaxDelay time.Duration

	mu           sync.RWMutex
	closed       bool
	fleetSubs    map[uint64]*fleetSubscriber
	nextID       uint64
	fleetStarted bool
	fleetDone    chan struct{}

	// seenMu guards seen, which remembers recently delivered changes so the copy
	// each other API replica publishes for the same change is dropped.
	seenMu    sync.Mutex
	seen      map[string]time.Time
	lastPrune time.Time
}

type fleetSubscriber struct {
	ch chan v1.FleetStreamEvent
	// stop detaches the context.AfterFunc that removes this subscriber.
	stop func() bool
}

var _ StreamBus = (*ValkeyStreamBus)(nil)

// NewValkeyStreamBus creates a ValkeyStreamBus backed by an existing valkey.Client.
func NewValkeyStreamBus(client valkey.Client, log logr.Logger) (*ValkeyStreamBus, error) {
	if client == nil {
		return nil, errors.New("valkey client must not be nil")
	}
	if log.GetSink() == nil {
		log = logr.Discard()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &ValkeyStreamBus{
		client:        client,
		log:           log,
		ctx:           ctx,
		cancel:        cancel,
		retryMinDelay: fleetResubscribeMinDelay,
		retryMaxDelay: fleetResubscribeMaxDelay,
		fleetSubs:     make(map[uint64]*fleetSubscriber),
		fleetDone:     make(chan struct{}),
		seen:          make(map[string]time.Time),
	}, nil
}

func (b *ValkeyStreamBus) Enabled() bool { return true }

func (b *ValkeyStreamBus) Ping(ctx context.Context) error {
	return b.client.Do(ctx, b.client.B().Ping().Build()).Error()
}

// Close ends every fleet subscription and waits for the shared subscriber to exit.
func (b *ValkeyStreamBus) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	for id, sub := range b.fleetSubs {
		sub.stop()
		close(sub.ch)
		delete(b.fleetSubs, id)
	}
	started := b.fleetStarted
	b.mu.Unlock()

	// Waiting happens outside the lock: the subscriber takes the read lock to deliver.
	b.cancel()
	if started {
		<-b.fleetDone
	}

	if b.ownsClient && b.client != nil {
		b.client.Close()
	}
	return nil
}

func (b *ValkeyStreamBus) PublishFleetEvent(ctx context.Context, ev v1.FleetStreamEvent) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal fleet event: %w", err)
	}
	return b.client.Do(ctx,
		b.client.B().Publish().Channel(fleetEventsChannel).Message(valkey.BinaryString(payload)).Build(),
	).Error()
}

// SubscribeFleetEvents registers a subscriber on the shared fleet subscription.
// The channel closes when ctx is done or the bus is closed.
func (b *ValkeyStreamBus) SubscribeFleetEvents(ctx context.Context) (<-chan v1.FleetStreamEvent, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		ch := make(chan v1.FleetStreamEvent)
		close(ch)
		return ch, nil
	}

	// Started lazily so a bus that never serves an SSE client holds no
	// subscription, and construction stays free of side effects. Once started
	// it lives until Close, so tabs that reconnect in quick succession reuse
	// the subscription rather than tearing it down and racing a replacement.
	if !b.fleetStarted {
		b.fleetStarted = true
		go b.runFleetSubscriber()
	}

	b.nextID++
	id := b.nextID
	sub := &fleetSubscriber{ch: make(chan v1.FleetStreamEvent, defaultStreamBufferSize)}
	// AfterFunc holds no goroutine until ctx is done, and Close detaches it,
	// so a subscriber whose ctx outlives the bus leaks nothing.
	sub.stop = context.AfterFunc(ctx, func() { b.removeFleetSubscriber(id) })
	b.fleetSubs[id] = sub
	return sub.ch, nil
}

func (b *ValkeyStreamBus) removeFleetSubscriber(id uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sub, ok := b.fleetSubs[id]; ok {
		delete(b.fleetSubs, id)
		close(sub.ch)
	}
}

// runFleetSubscriber holds the bus's single fleet subscription, resubscribing
// with capped exponential backoff whenever Receive ends before the bus closes.
func (b *ValkeyStreamBus) runFleetSubscriber() {
	defer close(b.fleetDone)
	delay := b.retryMinDelay
	for {
		started := time.Now()
		err := b.client.Receive(b.ctx, b.client.B().Subscribe().Channel(fleetEventsChannel).Build(), b.deliverFleetMessage)
		if b.ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("subscription ended")
		}
		// An attempt that stayed up longer than the cap was healthy, so the
		// next outage starts over from the shortest delay.
		if time.Since(started) >= b.retryMaxDelay {
			delay = b.retryMinDelay
		}
		// Events published while unsubscribed are gone. Ending every SSE stream makes
		// each client reconnect and reload its state instead of carrying a silent gap.
		// With no client attached nothing is lost, so an outage is only worth an
		// error once someone is watching.
		if dropped := b.dropFleetSubscribers(); dropped > 0 {
			b.log.Error(err, "fleet event subscription dropped; ended SSE streams and resubscribing",
				"channel", fleetEventsChannel, "retryIn", delay, "clients", dropped)
		} else {
			b.log.V(1).Info("fleet event subscription dropped; resubscribing",
				"channel", fleetEventsChannel, "retryIn", delay, "error", err.Error())
		}
		select {
		case <-b.ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, b.retryMaxDelay)
	}
}

// dropFleetSubscribers closes and unregisters every fleet subscriber and
// returns how many there were.
func (b *ValkeyStreamBus) dropFleetSubscribers() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(b.fleetSubs)
	for id, sub := range b.fleetSubs {
		sub.stop()
		close(sub.ch)
		delete(b.fleetSubs, id)
	}
	return n
}

// isRepeatedChange reports whether ev duplicates a change delivered within
// fleetDedupeWindow, and records it otherwise. Replicas publish the same
// (type, object, resourceVersion) for one write, or the same activity ID for
// activity frames; events that carry neither cannot be told apart, so they
// always pass.
func (b *ValkeyStreamBus) isRepeatedChange(ev v1.FleetStreamEvent) bool {
	var key string
	if ev.Type == v1.FleetStreamEventTypeActivity {
		if ev.Activity == nil || ev.Activity.Id == "" {
			return false
		}
		key = string(ev.Type) + "/" + ev.Activity.Id
	} else {
		if ev.ResourceVersion == nil || *ev.ResourceVersion == "" {
			return false
		}
		kind := ""
		if ev.ResourceKind != nil {
			kind = string(*ev.ResourceKind)
		}
		key = strings.Join([]string{
			string(ev.Type), kind,
			ptr.Deref(ev.Namespace, ""), ptr.Deref(ev.Name, ""), *ev.ResourceVersion,
		}, "/")
	}

	now := time.Now()
	b.seenMu.Lock()
	defer b.seenMu.Unlock()
	if now.Sub(b.lastPrune) > fleetDedupeWindow/2 {
		for k, at := range b.seen {
			if now.Sub(at) > fleetDedupeWindow {
				delete(b.seen, k)
			}
		}
		b.lastPrune = now
	}
	if at, ok := b.seen[key]; ok && now.Sub(at) <= fleetDedupeWindow {
		return true
	}
	b.seen[key] = now
	return false
}

// deliverFleetMessage decodes once and fans out without blocking, so a slow
// SSE client drops its own events instead of stalling the subscription.
func (b *ValkeyStreamBus) deliverFleetMessage(msg valkey.PubSubMessage) {
	var ev v1.FleetStreamEvent
	if err := json.Unmarshal([]byte(msg.Message), &ev); err != nil {
		b.log.Error(err, "failed to decode fleet stream event")
		return
	}
	if b.isRepeatedChange(ev) {
		return
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for _, sub := range b.fleetSubs {
		select {
		case sub.ch <- ev:
		default:
		}
	}
}

func (b *ValkeyStreamBus) SubscribeExecutionLogs(ctx context.Context, namespace, plan, executionID string) (<-chan v1.ExecutionStreamEvent, error) {
	channel := pubsub.ChannelForExecution(namespace, plan, executionID)
	out := make(chan v1.ExecutionStreamEvent, defaultStreamBufferSize)
	go func() {
		defer close(out)
		err := b.client.Receive(ctx, b.client.B().Subscribe().Channel(channel).Build(), func(msg valkey.PubSubMessage) {
			ev, decErr := decodeExecutionStreamEvent([]byte(msg.Message))
			if decErr != nil {
				b.log.Error(decErr, "failed to decode execution stream event", "channel", channel)
				return
			}
			select {
			case out <- ev:
			case <-ctx.Done():
			default:
			}
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			b.log.Error(err, "execution log pubsub receive exited", "channel", channel)
		}
	}()
	return out, nil
}

func decodeExecutionStreamEvent(raw []byte) (v1.ExecutionStreamEvent, error) {
	var src pubsub.Event
	if err := json.Unmarshal(raw, &src); err != nil {
		return v1.ExecutionStreamEvent{}, err
	}
	return executionStreamEventFromPubSub(src), nil
}

func executionStreamEventFromPubSub(src pubsub.Event) v1.ExecutionStreamEvent {
	return v1.ExecutionStreamEvent{
		Type:            v1.ExecutionStreamEventType(src.Type),
		Namespace:       src.Namespace,
		PlanName:        src.PlanName,
		TargetName:      optString(src.TargetName),
		ExecutionId:     src.ExecutionID,
		Timestamp:       src.Timestamp,
		Level:           optString(src.Level),
		Message:         optString(src.Message),
		Fields:          src.Fields,
		Phase:           optString(src.Phase),
		ProgressPercent: optInt32NonZero(src.ProgressPercent),
		Success:         src.Success,
		Error:           optString(src.Error),
	}
}

// StreamEvents streams filtered fleet status and exception updates via SSE.
func (s *Server) StreamEvents(w http.ResponseWriter, r *http.Request, params v1.StreamEventsParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	eventsCh, err := s.bus.SubscribeFleetEvents(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stream_error", err.Error(), nil)
		return
	}

	flusher, ok := prepareSSEHeaders(w)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming_unsupported", "response writer does not support flushing", nil)
		return
	}

	// Emit initial heartbeat immediately so clients and proxies receive the SSE stream open.
	_ = writeSSEFrame(w, flusher, string(v1.FleetStreamEventTypeHeartbeat), v1.FleetStreamEvent{
		Type:              v1.FleetStreamEventTypeHeartbeat,
		ControllerVersion: optString(s.controllerVersion),
		Timestamp:         s.clock.Now().UTC(),
	})

	ticker := time.NewTicker(s.keepAliveInterval)
	defer ticker.Stop()

	filterNS := ""
	if params.Namespace != nil {
		filterNS = *params.Namespace
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.draining:
			return
		case <-ticker.C:
			_ = writeSSEFrame(w, flusher, string(v1.FleetStreamEventTypeHeartbeat), v1.FleetStreamEvent{
				Type:              v1.FleetStreamEventTypeHeartbeat,
				ControllerVersion: optString(s.controllerVersion),
				Timestamp:         s.clock.Now().UTC(),
			})
		case ev, open := <-eventsCh:
			if !open {
				return
			}
			if !s.shouldDeliverFleetEvent(principal, filterNS, ev) {
				continue
			}
			if err := writeSSEFrame(w, flusher, string(ev.Type), ev); err != nil {
				return
			}
		}
	}
}

func (s *Server) shouldDeliverFleetEvent(principal *auth.Principal, filterNS string, ev v1.FleetStreamEvent) bool {
	if ev.Type == v1.FleetStreamEventTypeHeartbeat {
		return true
	}
	evNS := ptr.Deref(ev.Namespace, "")
	evName := ptr.Deref(ev.Name, "")
	if filterNS != "" && evNS != filterNS {
		return false
	}
	resource, ok := fleetEventResource(ev.ResourceKind)
	if !ok {
		return false
	}
	return s.enforcer.Enforce(principal, resource, auth.ActionGet, evNS+"/"+evName)
}

// fleetEventResource maps a fleet event's kind to the Casbin resource that
// guards the matching REST endpoint, so the stream never reveals an object
// the caller could not read. Unknown or missing kinds have no guard and are
// denied.
func fleetEventResource(kind *v1.FleetStreamResourceKind) (string, bool) {
	if kind == nil {
		return "", false
	}
	switch *kind {
	case v1.FleetStreamResourceKindHibernatePlan:
		return auth.ResourceStatusBoard, true
	case v1.FleetStreamResourceKindScheduleException:
		return auth.ResourceExceptions, true
	case v1.FleetStreamResourceKindCloudProvider, v1.FleetStreamResourceKindK8SCluster:
		return auth.ResourceConnectors, true
	default:
		return "", false
	}
}

// StreamExecutionLogs streams live runner logs, progress, and completion events via SSE.
func (s *Server) StreamExecutionLogs(w http.ResponseWriter, r *http.Request, namespace string, plan string, executionId string) {
	if _, ok := auth.PrincipalFromContext(r.Context()); !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	// Runners publish on a channel keyed by the bare execution ID. Over HTTP a raw
	// logsRef ("execution-id://x") never gets here: its slashes split the path. The
	// strip is defense in depth for direct callers, normalizing a stray prefix.
	executionId = strings.TrimPrefix(executionId, wellknown.ExecutionIDLogPrefix)
	if executionId == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "executionId is required", nil)
		return
	}

	eventsCh, err := s.bus.SubscribeExecutionLogs(r.Context(), namespace, plan, executionId)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stream_error", err.Error(), nil)
		return
	}

	flusher, ok := prepareSSEHeaders(w)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming_unsupported", "response writer does not support flushing", nil)
		return
	}

	_ = writeSSEFrame(w, flusher, string(v1.ExecutionStreamEventTypeHeartbeat), v1.ExecutionStreamEvent{
		Type:        v1.ExecutionStreamEventTypeHeartbeat,
		Namespace:   namespace,
		PlanName:    plan,
		ExecutionId: executionId,
		Timestamp:   s.clock.Now().UTC(),
	})

	ticker := time.NewTicker(s.keepAliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.draining:
			return
		case <-ticker.C:
			_ = writeSSEFrame(w, flusher, string(v1.ExecutionStreamEventTypeHeartbeat), v1.ExecutionStreamEvent{
				Type:        v1.ExecutionStreamEventTypeHeartbeat,
				Namespace:   namespace,
				PlanName:    plan,
				ExecutionId: executionId,
				Timestamp:   s.clock.Now().UTC(),
			})
		case ev, open := <-eventsCh:
			if !open {
				return
			}
			if err := writeSSEFrame(w, flusher, string(ev.Type), ev); err != nil {
				return
			}
		}
	}
}

func prepareSSEHeaders(w http.ResponseWriter) (http.Flusher, bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	return flusher, true
}

func writeSSEFrame(w http.ResponseWriter, flusher http.Flusher, eventName string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, data); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func optInt32NonZero(v int32) *int32 {
	if v == 0 {
		return nil
	}
	return &v
}
