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
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valkey-io/valkey-go"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"

	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/streaming/pubsub"
)

func TestMemoryBusPublisherBridgesRunnerEventsToSubscribers(t *testing.T) {
	bus := NewMemoryStreamBus()
	t.Cleanup(func() { _ = bus.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := bus.SubscribeExecutionLogs(ctx, "team-a", "nightly", "exec-7")
	require.NoError(t, err)
	other, err := bus.SubscribeExecutionLogs(ctx, "team-a", "nightly", "exec-8")
	require.NoError(t, err)

	pub := NewMemoryBusPublisher(bus)
	ts := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	pub.Publish(context.Background(), pubsub.ChannelForExecution("team-a", "nightly", "exec-7"), pubsub.Event{
		Type:        pubsub.EventTypeLog,
		Namespace:   "team-a",
		PlanName:    "nightly",
		TargetName:  "db",
		ExecutionID: "exec-7",
		Timestamp:   ts,
		Level:       "INFO",
		Message:     "stopping RDS instance db-1",
	})

	select {
	case ev := <-sub:
		assert.Equal(t, v1.ExecutionStreamEventTypeLog, ev.Type)
		assert.Equal(t, "exec-7", ev.ExecutionId)
		assert.Equal(t, "db", ptr.Deref(ev.TargetName, ""))
		assert.Equal(t, "stopping RDS instance db-1", ptr.Deref(ev.Message, ""))
		assert.Equal(t, ts, ev.Timestamp)
	case <-time.After(time.Second):
		t.Fatal("bridged event was not delivered to the matching subscriber")
	}
	select {
	case ev := <-other:
		t.Fatalf("event leaked to another execution's subscriber: %+v", ev)
	default:
	}

	// The bus belongs to the API backends; closing the publisher must leave it usable.
	require.NoError(t, pub.Close())
	pub.Publish(context.Background(), pubsub.ChannelForExecution("team-a", "nightly", "exec-7"), pubsub.Event{
		Type: pubsub.EventTypeProgress, Namespace: "team-a", PlanName: "nightly", ExecutionID: "exec-7",
	})
	select {
	case ev := <-sub:
		assert.Equal(t, v1.ExecutionStreamEventTypeProgress, ev.Type)
	case <-time.After(time.Second):
		t.Fatal("bus stopped delivering after the bridge publisher was closed")
	}
}

func TestShouldDeliverFleetEventAuthorizesByResourceKind(t *testing.T) {
	enforcer, err := auth.NewEnforcer(`
p, role:admin, *, *, */*, allow
p, role:board-only, statusboard, get, */*, allow
p, role:plan-scoped, statusboard, get, team-a/app, allow
p, role:plan-scoped, exceptions, get, team-a/*, allow
p, role:plan-scoped, connectors, get, team-a/*, allow

g, group:admin, role:admin
g, group:board-only, role:board-only
g, group:plan-scoped, role:plan-scoped
`, "")
	require.NoError(t, err)
	srv := &Server{enforcer: enforcer}

	admin := &auth.Principal{Subject: "github:root", Groups: []string{"group:admin"}}
	boardOnly := &auth.Principal{Subject: "github:viewer", Groups: []string{"group:board-only"}}
	planScoped := &auth.Principal{Subject: "github:bob", Groups: []string{"group:plan-scoped"}}

	event := func(kind *v1.FleetStreamResourceKind, ns, name string) v1.FleetStreamEvent {
		return v1.FleetStreamEvent{
			Type:         v1.FleetStreamEventTypePlanUpdated,
			ResourceKind: kind,
			Namespace:    ptr.To(ns),
			Name:         ptr.To(name),
		}
	}
	plan := ptrFleetKind(v1.FleetStreamResourceKindHibernatePlan)
	exception := ptrFleetKind(v1.FleetStreamResourceKindScheduleException)
	cloudProvider := ptrFleetKind(v1.FleetStreamResourceKindCloudProvider)
	k8sCluster := ptrFleetKind(v1.FleetStreamResourceKindK8SCluster)

	tests := []struct {
		name      string
		principal *auth.Principal
		filterNS  string
		ev        v1.FleetStreamEvent
		want      bool
	}{
		{"heartbeat always delivered", boardOnly, "", v1.FleetStreamEvent{Type: v1.FleetStreamEventTypeHeartbeat}, true},

		{"statusboard grant delivers plans", boardOnly, "", event(plan, "team-b", "x"), true},
		{"statusboard grant does not leak exceptions", boardOnly, "", event(exception, "team-a", "e"), false},
		{"statusboard grant does not leak cloud providers", boardOnly, "", event(cloudProvider, "team-a", "aws"), false},
		{"statusboard grant does not leak k8s clusters", boardOnly, "", event(k8sCluster, "team-a", "eks"), false},

		{"plan-scoped user sees its plan", planScoped, "", event(plan, "team-a", "app"), true},
		{"plan-scoped user misses sibling plan", planScoped, "", event(plan, "team-a", "other"), false},
		{"exceptions grant delivers exceptions", planScoped, "", event(exception, "team-a", "e"), true},
		{"exceptions grant is namespace scoped", planScoped, "", event(exception, "team-b", "e"), false},
		{"connectors grant delivers cloud providers", planScoped, "", event(cloudProvider, "team-a", "aws"), true},
		{"connectors grant delivers k8s clusters", planScoped, "", event(k8sCluster, "team-a", "eks"), true},
		{"connectors grant is namespace scoped", planScoped, "", event(k8sCluster, "team-b", "eks"), false},

		{"namespace filter drops other namespaces", admin, "team-a", event(plan, "team-b", "x"), false},
		{"namespace filter keeps matching namespace", admin, "team-a", event(plan, "team-a", "x"), true},
		{"nil kind denied even for admin", admin, "", event(nil, "team-a", "x"), false},
		{"unknown kind denied even for admin", admin, "", event(ptrFleetKind("Pod"), "team-a", "x"), false},
		{"activity frame for plan respects statusboard grant", boardOnly, "", v1.FleetStreamEvent{
			Type: v1.FleetStreamEventTypeActivity, ResourceKind: plan, Namespace: ptr.To("team-a"), Name: ptr.To("app"),
		}, true},
		{"activity frame for exception denied to statusboard-only", boardOnly, "", v1.FleetStreamEvent{
			Type: v1.FleetStreamEventTypeActivity, ResourceKind: exception, Namespace: ptr.To("team-a"), Name: ptr.To("e"),
		}, false},
		{"activity frame respects namespace filter", admin, "team-a", v1.FleetStreamEvent{
			Type: v1.FleetStreamEventTypeActivity, ResourceKind: plan, Namespace: ptr.To("team-b"), Name: ptr.To("app"),
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, srv.shouldDeliverFleetEvent(tt.principal, tt.filterNS, tt.ev))
		})
	}
}

// fakePubSubClient stands in for Valkey so the fleet fan-out can be tested
// without a server. Only B and Receive are used by the fleet subscriber; the
// embedded nil interface panics if anything else is called.
type fakePubSubClient struct {
	valkey.Client

	mu       sync.Mutex
	receives int
	commands [][]string
	handler  func(valkey.PubSubMessage)
	drop     chan error
}

func newFakePubSubClient() *fakePubSubClient {
	return &fakePubSubClient{drop: make(chan error)}
}

func (c *fakePubSubClient) B() valkey.Builder { return valkey.Builder{} }

func (c *fakePubSubClient) Receive(ctx context.Context, cmd valkey.Completed, fn func(valkey.PubSubMessage)) error {
	c.mu.Lock()
	c.receives++
	c.commands = append(c.commands, append([]string(nil), cmd.Commands()...))
	c.handler = fn
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.handler = nil
		c.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-c.drop:
		return err
	}
}

func (c *fakePubSubClient) receiveCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.receives
}

// publish delivers ev the way valkey-go does: by calling the active Receive handler.
func (c *fakePubSubClient) publish(t *testing.T, ev v1.FleetStreamEvent) {
	t.Helper()
	var fn func(valkey.PubSubMessage)
	require.Eventually(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		fn = c.handler
		return fn != nil
	}, time.Second, time.Millisecond, "no active fleet subscription")
	raw, err := json.Marshal(ev)
	require.NoError(t, err)
	fn(valkey.PubSubMessage{Channel: fleetEventsChannel, Message: string(raw)})
}

func newTestValkeyStreamBus(t *testing.T) (*ValkeyStreamBus, *fakePubSubClient) {
	t.Helper()
	fc := newFakePubSubClient()
	bus, err := NewValkeyStreamBus(fc, logr.Discard())
	require.NoError(t, err)
	bus.retryMinDelay = time.Millisecond
	bus.retryMaxDelay = 5 * time.Millisecond
	t.Cleanup(func() { _ = bus.Close() })
	return bus, fc
}

func planEvent(name string) v1.FleetStreamEvent {
	return v1.FleetStreamEvent{
		Type:         v1.FleetStreamEventTypePlanUpdated,
		ResourceKind: ptrFleetKind(v1.FleetStreamResourceKindHibernatePlan),
		Namespace:    ptr.To("team-a"),
		Name:         ptr.To(name),
	}
}

func receiveFleet(t *testing.T, ch <-chan v1.FleetStreamEvent) v1.FleetStreamEvent {
	t.Helper()
	select {
	case ev, ok := <-ch:
		require.True(t, ok, "subscriber channel closed unexpectedly")
		return ev
	case <-time.After(time.Second):
		t.Fatal("fleet event was not delivered")
		return v1.FleetStreamEvent{}
	}
}

func requireClosed(t *testing.T, ch <-chan v1.FleetStreamEvent) {
	t.Helper()
	require.Eventually(t, func() bool {
		select {
		case _, ok := <-ch:
			return !ok
		default:
			return false
		}
	}, time.Second, time.Millisecond, "subscriber channel was not closed")
}

func TestValkeyStreamBusStartsFleetSubscriptionLazily(t *testing.T) {
	bus, fc := newTestValkeyStreamBus(t)

	// Construction alone must not subscribe; Close must not wait on a subscriber that never started.
	time.Sleep(10 * time.Millisecond)
	assert.Zero(t, fc.receiveCount())
	require.NoError(t, bus.Close())
	assert.Zero(t, fc.receiveCount())
}

func TestValkeyStreamBusFansOutFleetEventsThroughOneSubscription(t *testing.T) {
	bus, fc := newTestValkeyStreamBus(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	subs := make([]<-chan v1.FleetStreamEvent, 3)
	for i := range subs {
		ch, err := bus.SubscribeFleetEvents(ctx)
		require.NoError(t, err)
		subs[i] = ch
	}

	fc.publish(t, planEvent("nightly"))
	for _, ch := range subs {
		ev := receiveFleet(t, ch)
		assert.Equal(t, "nightly", ptr.Deref(ev.Name, ""))
	}

	assert.Equal(t, 1, fc.receiveCount(), "every SSE client must share one Valkey subscription")
	fc.mu.Lock()
	assert.Equal(t, [][]string{{"SUBSCRIBE", fleetEventsChannel}}, fc.commands)
	fc.mu.Unlock()

	// A malformed payload is dropped without ending the subscription.
	fc.mu.Lock()
	fn := fc.handler
	fc.mu.Unlock()
	fn(valkey.PubSubMessage{Channel: fleetEventsChannel, Message: "{not json"})
	fc.publish(t, planEvent("after-garbage"))
	for _, ch := range subs {
		assert.Equal(t, "after-garbage", ptr.Deref(receiveFleet(t, ch).Name, ""))
	}
}

func TestValkeyStreamBusUnsubscribeOnContextCancel(t *testing.T) {
	bus, fc := newTestValkeyStreamBus(t)

	leaveCtx, leave := context.WithCancel(context.Background())
	stayCtx, stay := context.WithCancel(context.Background())
	defer stay()

	leaving, err := bus.SubscribeFleetEvents(leaveCtx)
	require.NoError(t, err)
	staying, err := bus.SubscribeFleetEvents(stayCtx)
	require.NoError(t, err)

	leave()
	requireClosed(t, leaving)
	bus.mu.RLock()
	assert.Len(t, bus.fleetSubs, 1)
	bus.mu.RUnlock()

	fc.publish(t, planEvent("still-here"))
	assert.Equal(t, "still-here", ptr.Deref(receiveFleet(t, staying).Name, ""))
	assert.Equal(t, 1, fc.receiveCount(), "a client leaving must not touch the shared subscription")

	// A ctx that is already done yields a channel that closes straight away.
	done, cancelDone := context.WithCancel(context.Background())
	cancelDone()
	gone, err := bus.SubscribeFleetEvents(done)
	require.NoError(t, err)
	requireClosed(t, gone)
}

func TestValkeyStreamBusSlowSubscriberDoesNotBlockOthers(t *testing.T) {
	bus, fc := newTestValkeyStreamBus(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	slow, err := bus.SubscribeFleetEvents(ctx) // never read until the end
	require.NoError(t, err)
	fast, err := bus.SubscribeFleetEvents(ctx)
	require.NoError(t, err)

	fc.publish(t, planEvent("warm-up"))
	receiveFleet(t, fast)
	<-slow
	fc.mu.Lock()
	deliver := fc.handler
	fc.mu.Unlock()

	total := defaultStreamBufferSize + 10
	published := make(chan struct{})
	go func() {
		defer close(published)
		for i := range total {
			want := fmt.Sprintf("ev-%d", i)
			raw, _ := json.Marshal(planEvent(want))
			deliver(valkey.PubSubMessage{Channel: fleetEventsChannel, Message: string(raw)})
			// Draining after each publish keeps the fast buffer from filling,
			// so any loss on its side would mean the slow one held it up.
			select {
			case ev := <-fast:
				assert.Equal(t, want, ptr.Deref(ev.Name, ""))
			case <-time.After(time.Second):
				t.Errorf("fast subscriber missed %s", want)
				return
			}
		}
	}()

	select {
	case <-published:
	case <-time.After(5 * time.Second):
		// Unblock the stuck delivery so cleanup can Close instead of hanging.
		go func() {
			for range slow {
			}
		}()
		t.Fatal("a full subscriber buffer blocked the shared fleet subscriber")
	}
	assert.Len(t, slow, defaultStreamBufferSize, "the slow subscriber keeps a full buffer and drops the overflow")
}

func TestValkeyStreamBusResubscribesAfterReceiveError(t *testing.T) {
	bus, fc := newTestValkeyStreamBus(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, err := bus.SubscribeFleetEvents(ctx)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return fc.receiveCount() == 1 }, time.Second, time.Millisecond)

	fc.drop <- errors.New("connection reset")
	require.Eventually(t, func() bool { return fc.receiveCount() == 2 }, time.Second, time.Millisecond)

	// A subscription that ends without an error is just as gone; resubscribe then too.
	fc.drop <- nil
	require.Eventually(t, func() bool { return fc.receiveCount() == 3 }, time.Second, time.Millisecond)

	// Clients that connect after the drop are served by the re-established subscription.
	fresh, err := bus.SubscribeFleetEvents(ctx)
	require.NoError(t, err)
	fc.publish(t, planEvent("after-reconnect"))
	assert.Equal(t, "after-reconnect", ptr.Deref(receiveFleet(t, fresh).Name, ""))
}

// A dropped subscription silently loses every event published meanwhile. Ending
// the SSE streams makes each client reconnect, and the UI reloads its state on
// every (re)open, so the gap closes instead of staying stale until the next event.
func TestValkeyStreamBusDropEndsExistingSubscribers(t *testing.T) {
	bus, fc := newTestValkeyStreamBus(t)

	a, err := bus.SubscribeFleetEvents(context.Background())
	require.NoError(t, err)
	b, err := bus.SubscribeFleetEvents(context.Background())
	require.NoError(t, err)
	require.Eventually(t, func() bool { return fc.receiveCount() == 1 }, time.Second, time.Millisecond)

	fc.drop <- errors.New("connection reset")
	requireClosed(t, a)
	requireClosed(t, b)

	bus.mu.RLock()
	assert.Empty(t, bus.fleetSubs, "dropped subscribers must be unregistered")
	bus.mu.RUnlock()
}

// Every API replica watches the same cluster and publishes the same change, so a
// client on one replica receives one copy per replica unless repeats are dropped.
func TestValkeyStreamBusDropsRepeatedChangeFromOtherReplicas(t *testing.T) {
	bus, fc := newTestValkeyStreamBus(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := bus.SubscribeFleetEvents(ctx)
	require.NoError(t, err)

	withRV := func(name, rv string) v1.FleetStreamEvent {
		ev := planEvent(name)
		ev.ResourceVersion = ptr.To(rv)
		return ev
	}

	fc.publish(t, withRV("nightly", "10"))
	fc.publish(t, withRV("nightly", "10")) // the same change seen by a second replica
	fc.publish(t, withRV("nightly", "11")) // a later change to the same object
	fc.publish(t, withRV("other", "10"))   // the same version of a different object

	var got []string
	for range 3 {
		ev := receiveFleet(t, sub)
		got = append(got, ptr.Deref(ev.Name, "")+"@"+ptr.Deref(ev.ResourceVersion, ""))
	}
	assert.Equal(t, []string{"nightly@10", "nightly@11", "other@10"}, got)
	select {
	case ev := <-sub:
		t.Fatalf("repeated change was delivered twice: %+v", ev)
	case <-time.After(20 * time.Millisecond):
	}

	// Events without a version cannot be told apart, so none is ever dropped.
	fc.publish(t, planEvent("unversioned"))
	fc.publish(t, planEvent("unversioned"))
	assert.Equal(t, "unversioned", ptr.Deref(receiveFleet(t, sub).Name, ""))
	assert.Equal(t, "unversioned", ptr.Deref(receiveFleet(t, sub).Name, ""))

	// Activity events deduplicate by Activity.Id.
	actEvent := func(id string) v1.FleetStreamEvent {
		rk := v1.FleetStreamResourceKindHibernatePlan
		return v1.FleetStreamEvent{
			Type:         v1.FleetStreamEventTypeActivity,
			ResourceKind: &rk,
			Namespace:    ptr.To("team-a"),
			Name:         ptr.To("nightly"),
			Activity: &v1.ActivityEvent{
				Id:           id,
				Category:     v1.ActivityCategoryPlan,
				Kind:         v1.ActivityEventKindPlanFailed,
				Severity:     v1.ActivitySeverityError,
				ResourceKind: rk,
				Namespace:    "team-a",
				Name:         "nightly",
				Title:        "nightly entered Error",
			},
		}
	}
	fc.publish(t, actEvent("evt:abc"))
	fc.publish(t, actEvent("evt:abc")) // duplicate from another replica
	fc.publish(t, actEvent("evt:def")) // distinct activity event

	firstAct := receiveFleet(t, sub)
	secondAct := receiveFleet(t, sub)
	require.NotNil(t, firstAct.Activity)
	require.NotNil(t, secondAct.Activity)
	assert.Equal(t, "evt:abc", firstAct.Activity.Id)
	assert.Equal(t, "evt:def", secondAct.Activity.Id)
	select {
	case ev := <-sub:
		t.Fatalf("duplicate activity event was delivered twice: %+v", ev)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestValkeyStreamBusCloseEndsSubscribers(t *testing.T) {
	bus, fc := newTestValkeyStreamBus(t)

	// Long-lived contexts: Close, not cancellation, must end these subscribers.
	a, err := bus.SubscribeFleetEvents(context.Background())
	require.NoError(t, err)
	b, err := bus.SubscribeFleetEvents(context.Background())
	require.NoError(t, err)
	require.Eventually(t, func() bool { return fc.receiveCount() == 1 }, time.Second, time.Millisecond)

	require.NoError(t, bus.Close())
	requireClosed(t, a)
	requireClosed(t, b)

	// Close returns only after the shared subscriber goroutine has exited.
	select {
	case <-bus.fleetDone:
	default:
		t.Fatal("fleet subscriber still running after Close")
	}
	bus.mu.RLock()
	assert.Empty(t, bus.fleetSubs)
	bus.mu.RUnlock()

	require.NoError(t, bus.Close(), "Close must be idempotent")
	late, err := bus.SubscribeFleetEvents(context.Background())
	require.NoError(t, err)
	requireClosed(t, late)
	assert.Equal(t, 1, fc.receiveCount(), "a closed bus must not resubscribe")
}

func TestStreamEventsHeartbeatIncludesControllerVersion(t *testing.T) {
	bus := NewMemoryStreamBus()
	t.Cleanup(func() { _ = bus.Close() })

	srv := &Server{
		bus:               bus,
		clock:             clocktesting.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)),
		keepAliveInterval: time.Hour,
		controllerVersion: "v1.13.0",
		draining:          make(chan struct{}),
	}

	reqCtx, cancel := context.WithCancel(context.Background())
	reqCtx = auth.ContextWithPrincipal(reqCtx, &auth.Principal{Subject: "alice"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/events", nil).WithContext(reqCtx)
	rec := httptest.NewRecorder()

	// Cancel right after StreamEvents writes the initial heartbeat and enters the select loop.
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	srv.StreamEvents(rec, req, v1.StreamEventsParams{})

	body := rec.Body.String()
	require.Contains(t, body, "event: heartbeat\n")

	var dataLine string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "data: ") {
			dataLine = strings.TrimPrefix(line, "data: ")
			break
		}
	}
	require.NotEmpty(t, dataLine)

	var ev v1.FleetStreamEvent
	require.NoError(t, json.Unmarshal([]byte(dataLine), &ev))
	assert.Equal(t, v1.FleetStreamEventTypeHeartbeat, ev.Type)
	assert.Equal(t, "v1.13.0", ptr.Deref(ev.ControllerVersion, ""))
}
