/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package pubsub

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valkey-io/valkey-go"
	"k8s.io/utils/ptr"
)

type recordedPublish struct {
	command []string
	channel string
	payload string
}

type stubValkeyClient struct {
	mu        sync.Mutex
	published []recordedPublish
	doFn      func(ctx context.Context, cmd valkey.Completed) valkey.ValkeyResult
	closed    atomic.Int32
}

func (c *stubValkeyClient) B() valkey.Builder {
	return valkey.Builder{}
}

func (c *stubValkeyClient) Do(ctx context.Context, cmd valkey.Completed) valkey.ValkeyResult {
	cmds := cmd.Commands()
	cp := make([]string, len(cmds))
	copy(cp, cmds)

	if c.doFn != nil {
		res := c.doFn(ctx, cmd)
		if res.Error() != nil {
			return res
		}
	}

	c.mu.Lock()
	var ch, msg string
	if len(cp) >= 3 {
		ch = cp[1]
		msg = cp[2]
	}
	c.published = append(c.published, recordedPublish{
		command: cp,
		channel: ch,
		payload: msg,
	})
	c.mu.Unlock()

	return valkey.NewResult(valkey.ValkeyMessage{}, nil)
}

func (c *stubValkeyClient) DoMulti(context.Context, ...valkey.Completed) []valkey.ValkeyResult {
	return nil
}

func (c *stubValkeyClient) Receive(context.Context, valkey.Completed, func(valkey.PubSubMessage)) error {
	return nil
}

func (c *stubValkeyClient) Close() {
	c.closed.Add(1)
}

func (c *stubValkeyClient) DoCache(context.Context, valkey.Cacheable, time.Duration) valkey.ValkeyResult {
	return valkey.ValkeyResult{}
}

func (c *stubValkeyClient) DoMultiCache(context.Context, ...valkey.CacheableTTL) []valkey.ValkeyResult {
	return nil
}

func (c *stubValkeyClient) DoStream(context.Context, valkey.Completed) valkey.ValkeyResultStream {
	return valkey.ValkeyResultStream{}
}

func (c *stubValkeyClient) DoMultiStream(context.Context, ...valkey.Completed) valkey.MultiValkeyResultStream {
	return valkey.MultiValkeyResultStream{}
}

func (c *stubValkeyClient) Dedicated(func(valkey.DedicatedClient) error) error {
	return nil
}

func (c *stubValkeyClient) Dedicate() (valkey.DedicatedClient, func()) {
	return nil, func() {}
}

func (c *stubValkeyClient) Nodes() map[string]valkey.Client {
	return nil
}

func (c *stubValkeyClient) Mode() valkey.ClientMode {
	return valkey.ClientModeStandalone
}

func (c *stubValkeyClient) records() []recordedPublish {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]recordedPublish, len(c.published))
	copy(out, c.published)
	return out
}

func TestChannelForExecution(t *testing.T) {
	ch := ChannelForExecution("prod", "nightly-sleep", "exec-123")
	assert.Equal(t, "hibernator:exec:prod:nightly-sleep:exec-123", ch)
}

func TestNoopPublisher(t *testing.T) {
	var p Publisher = NoopPublisher{}
	p.Publish(context.Background(), "hibernator:exec:default:plan:exec-1", Event{
		Type:        EventTypeLog,
		Namespace:   "default",
		PlanName:    "plan",
		TargetName:  "rds",
		ExecutionID: "exec-1",
		Message:     "ignored",
	})
	assert.NoError(t, p.Close())
}

func TestValkeyPublisher_PublishEvents(t *testing.T) {
	stub := &stubValkeyClient{}
	pub := NewValkeyPublisherWithClient(stub, logr.Discard())

	ts := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	ch := ChannelForExecution("default", "dev-plan", "exec-42")

	logEvent := Event{
		Type:        EventTypeLog,
		Namespace:   "default",
		PlanName:    "dev-plan",
		TargetName:  "eks",
		ExecutionID: "exec-42",
		Timestamp:   ts,
		Level:       "INFO",
		Message:     "scaling nodegroup to zero",
		Fields:      map[string]string{"nodegroup": "workers"},
	}
	progressEvent := Event{
		Type:            EventTypeProgress,
		Namespace:       "default",
		PlanName:        "dev-plan",
		TargetName:      "eks",
		ExecutionID:     "exec-42",
		Timestamp:       ts.Add(time.Second),
		Phase:           "Scaling",
		ProgressPercent: 50,
		Message:         "halfway done",
	}
	completionEvent := Event{
		Type:        EventTypeCompletion,
		Namespace:   "default",
		PlanName:    "dev-plan",
		TargetName:  "eks",
		ExecutionID: "exec-42",
		Timestamp:   ts.Add(2 * time.Second),
		Success:     ptr.To(true),
	}

	pub.Publish(context.Background(), ch, logEvent)
	pub.Publish(context.Background(), ch, progressEvent)
	pub.Publish(context.Background(), ch, completionEvent)

	require.NoError(t, pub.Close())

	// Caller-owned client must not be closed by NewValkeyPublisherWithClient.
	assert.Equal(t, int32(0), stub.closed.Load())
	assert.Equal(t, uint64(0), pub.Dropped())

	recs := stub.records()
	require.Len(t, recs, 3)

	expected := []Event{logEvent, progressEvent, completionEvent}
	for i, rec := range recs {
		require.Len(t, rec.command, 3)
		assert.Equal(t, "PUBLISH", rec.command[0])
		assert.Equal(t, ch, rec.channel)

		var got Event
		require.NoError(t, json.Unmarshal([]byte(rec.payload), &got))
		assert.Equal(t, expected[i], got)
	}

	// Verify omitempty on completion event without Error.
	var raw map[string]any
	require.NoError(t, json.Unmarshal([]byte(recs[2].payload), &raw))
	_, hasError := raw["error"]
	assert.False(t, hasError, "expected empty Error field to be omitted")
	_, hasLevel := raw["level"]
	assert.False(t, hasLevel, "expected empty Level field to be omitted")
}

func TestValkeyPublisher_NonBlockingDropWhenBlocked(t *testing.T) {
	firstStarted := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	stub := &stubValkeyClient{
		doFn: func(ctx context.Context, _ valkey.Completed) valkey.ValkeyResult {
			once.Do(func() {
				close(firstStarted)
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
			return valkey.NewResult(valkey.ValkeyMessage{}, nil)
		},
	}

	pub := NewValkeyPublisherWithClient(
		stub,
		logr.Discard(),
		WithBufferSize(2),
		WithPublishTimeout(2*time.Second),
	)

	ch := ChannelForExecution("ns", "plan", "exec-drop")

	// First event gets picked up by the worker and blocks inside Do.
	pub.Publish(context.Background(), ch, Event{Type: EventTypeLog, Message: "in-flight"})
	<-firstStarted

	// Next 2 events fill the buffer (size 2).
	pub.Publish(context.Background(), ch, Event{Type: EventTypeLog, Message: "buffered-1"})
	pub.Publish(context.Background(), ch, Event{Type: EventTypeLog, Message: "buffered-2"})

	// Next 5 events must return immediately without blocking and be counted as dropped.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 5; i++ {
			pub.Publish(context.Background(), ch, Event{Type: EventTypeLog, Message: "dropped"})
		}
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("Publish blocked when buffer was full")
	}

	assert.Equal(t, uint64(5), pub.Dropped())

	close(release)
	require.NoError(t, pub.Close())

	recs := stub.records()
	assert.Len(t, recs, 3)
}

func TestValkeyPublisher_CloseIdempotencyAndPostCloseSafety(t *testing.T) {
	stub := &stubValkeyClient{}
	pub := NewValkeyPublisherWithClient(stub, logr.Discard())
	pub.ownsClient = true

	// Concurrent Publish calls alongside Close must never panic or race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				pub.Publish(context.Background(), "hibernator:exec:ns:plan:exec-1", Event{
					Type:    EventTypeLog,
					Message: "concurrent",
				})
			}
		}()
	}

	assert.NoError(t, pub.Close())
	wg.Wait()

	// Multiple Close calls are idempotent and only close owned client once.
	assert.NoError(t, pub.Close())
	assert.NoError(t, pub.Close())
	assert.Equal(t, int32(1), stub.closed.Load())

	// Publish after Close must not panic and must not publish further messages.
	before := len(stub.records())
	assert.NotPanics(t, func() {
		pub.Publish(context.Background(), "hibernator:exec:ns:plan:exec-1", Event{
			Type:    EventTypeCompletion,
			Success: ptr.To(true),
		})
	})
	assert.Len(t, stub.records(), before)
}

func TestValkeyPublisher_DoErrorDoesNotStopWorker(t *testing.T) {
	var calls atomic.Int32
	stub := &stubValkeyClient{
		doFn: func(_ context.Context, _ valkey.Completed) valkey.ValkeyResult {
			if calls.Add(1) == 1 {
				return valkey.NewErrorResult(errors.New("temporary valkey failure"))
			}
			return valkey.NewResult(valkey.ValkeyMessage{}, nil)
		},
	}

	pub := NewValkeyPublisherWithClient(stub, logr.Discard())
	ch := ChannelForExecution("ns", "plan", "exec-err")

	pub.Publish(context.Background(), ch, Event{Type: EventTypeLog, Message: "first-fails"})
	pub.Publish(context.Background(), ch, Event{Type: EventTypeLog, Message: "second-succeeds"})

	require.NoError(t, pub.Close())

	recs := stub.records()
	require.Len(t, recs, 1)
	var got Event
	require.NoError(t, json.Unmarshal([]byte(recs[0].payload), &got))
	assert.Equal(t, "second-succeeds", got.Message)
}

func TestValkeyPublisher_DrainTimeoutCancelsHungPublish(t *testing.T) {
	started := make(chan struct{})
	stub := &stubValkeyClient{
		doFn: func(ctx context.Context, _ valkey.Completed) valkey.ValkeyResult {
			close(started)
			<-ctx.Done()
			return valkey.NewErrorResult(ctx.Err())
		},
	}

	pub := NewValkeyPublisherWithClient(
		stub,
		logr.Discard(),
		WithPublishTimeout(5*time.Second),
		WithDrainTimeout(50*time.Millisecond),
	)

	pub.Publish(context.Background(), "hibernator:exec:ns:plan:exec-hang", Event{Type: EventTypeLog, Message: "hang"})
	<-started

	start := time.Now()
	require.NoError(t, pub.Close())
	assert.Less(t, time.Since(start), time.Second, "Close should cancel hung publish after drainTimeout")
}

func TestNewValkeyPublisher_InvalidAddresses(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedAddr := ln.Addr().String()
	require.NoError(t, ln.Close())

	tests := []struct {
		name           string
		addr           string
		mustNotContain string
	}{
		{name: "empty address", addr: ""},
		{name: "whitespace-only address", addr: "   \t\n  "},
		{name: "invalid URL scheme", addr: "http://127.0.0.1:6379"},
		{name: "scheme-less credentials rejected before dial", addr: "hibernator:supersecret@valkey:6379", mustNotContain: "supersecret"},
		{name: "unreachable host:port", addr: closedAddr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pub, err := NewValkeyPublisher(tt.addr, logr.Discard())
			require.Error(t, err)
			assert.Nil(t, pub)
			if tt.mustNotContain != "" {
				assert.NotContains(t, err.Error(), tt.mustNotContain)
			}
		})
	}
}
