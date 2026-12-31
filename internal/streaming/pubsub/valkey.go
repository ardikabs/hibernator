/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package pubsub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	"github.com/valkey-io/valkey-go"
)

const (
	// DefaultBufferSize is the default capacity of the async publish buffer.
	DefaultBufferSize = 256
	// DefaultPublishTimeout is the default per-message Valkey publish timeout.
	DefaultPublishTimeout = 2 * time.Second
	defaultDrainTimeout   = 5 * time.Second
)

type valkeyOptions struct {
	bufferSize     int
	publishTimeout time.Duration
	drainTimeout   time.Duration
}

// ValkeyOption configures a ValkeyPublisher.
type ValkeyOption func(*valkeyOptions)

// WithBufferSize sets the capacity of the async publish queue.
// Non-positive values are ignored.
func WithBufferSize(size int) ValkeyOption {
	return func(o *valkeyOptions) {
		if size > 0 {
			o.bufferSize = size
		}
	}
}

// WithPublishTimeout sets the per-message Valkey PUBLISH timeout.
// Non-positive values are ignored.
func WithPublishTimeout(timeout time.Duration) ValkeyOption {
	return func(o *valkeyOptions) {
		if timeout > 0 {
			o.publishTimeout = timeout
		}
	}
}

// WithDrainTimeout sets the maximum time Close waits for queued messages to drain.
// Non-positive values are ignored.
func WithDrainTimeout(timeout time.Duration) ValkeyOption {
	return func(o *valkeyOptions) {
		if timeout > 0 {
			o.drainTimeout = timeout
		}
	}
}

type publishMessage struct {
	channel string
	event   Event
}

// ValkeyPublisher asynchronously publishes execution events to Valkey Pub/Sub.
// Publish calls are non-blocking: when the internal buffer is full, new events
// are dropped and counted via Dropped().
type ValkeyPublisher struct {
	client         valkey.Client
	ownsClient     bool
	log            logr.Logger
	publishTimeout time.Duration
	drainTimeout   time.Duration

	ch         chan publishMessage
	mu         sync.RWMutex
	closed     bool
	closeOnce  sync.Once
	workerDone chan struct{}
	ctx        context.Context
	cancel     context.CancelFunc
	dropped    atomic.Uint64
}

var _ Publisher = (*ValkeyPublisher)(nil)

// NewValkeyPublisher connects to Valkey at addr (either host:port or a valkey/redis URL)
// and returns an async ValkeyPublisher that owns and closes the underlying client on Close().
func NewValkeyPublisher(addr string, log logr.Logger, opts ...ValkeyOption) (*ValkeyPublisher, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil, fmt.Errorf("valkey address must not be empty")
	}
	if !strings.Contains(addr, "://") && strings.Contains(addr, "@") {
		return nil, fmt.Errorf("invalid valkey address: include a scheme such as valkey:// or valkeys:// when supplying credentials")
	}

	var clientOpt valkey.ClientOption
	if strings.Contains(addr, "://") {
		var err error
		clientOpt, err = valkey.ParseURL(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid valkey URL")
		}
	} else {
		clientOpt = valkey.ClientOption{
			InitAddress: []string{addr},
		}
	}
	clientOpt.DisableCache = true

	client, err := valkey.NewClient(clientOpt)
	if err != nil {
		return nil, fmt.Errorf("failed to create valkey client: %w", err)
	}

	return newValkeyPublisher(client, true, log, opts...), nil
}

// NewValkeyPublisherWithClient creates a ValkeyPublisher backed by an existing valkey.Client.
// The caller retains ownership of client; Close() drains the worker but does not close client.
func NewValkeyPublisherWithClient(client valkey.Client, log logr.Logger, opts ...ValkeyOption) *ValkeyPublisher {
	return newValkeyPublisher(client, false, log, opts...)
}

func newValkeyPublisher(client valkey.Client, ownsClient bool, log logr.Logger, opts ...ValkeyOption) *ValkeyPublisher {
	cfg := valkeyOptions{
		bufferSize:     DefaultBufferSize,
		publishTimeout: DefaultPublishTimeout,
		drainTimeout:   defaultDrainTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	p := &ValkeyPublisher{
		client:         client,
		ownsClient:     ownsClient,
		log:            log,
		publishTimeout: cfg.publishTimeout,
		drainTimeout:   cfg.drainTimeout,
		ch:             make(chan publishMessage, cfg.bufferSize),
		workerDone:     make(chan struct{}),
		ctx:            ctx,
		cancel:         cancel,
	}

	go p.run()
	return p
}

// Publish enqueues event for asynchronous delivery on channel without blocking.
// If the buffer is full, the event is dropped and the Dropped counter is incremented.
// Calling Publish after Close is a safe no-op.
func (p *ValkeyPublisher) Publish(_ context.Context, channel string, event Event) {
	p.mu.RLock()
	if p.closed {
		p.mu.RUnlock()
		return
	}
	select {
	case p.ch <- publishMessage{channel: channel, event: event}:
	default:
		p.dropped.Add(1)
	}
	p.mu.RUnlock()
}

// Dropped returns the number of events dropped due to a full publish buffer.
func (p *ValkeyPublisher) Dropped() uint64 {
	return p.dropped.Load()
}

// Close signals shutdown once, waits for queued events to drain (up to drainTimeout),
// and closes the underlying valkey.Client if owned by this publisher.
func (p *ValkeyPublisher) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		close(p.ch)
		p.mu.Unlock()

		timer := time.NewTimer(p.drainTimeout)
		defer timer.Stop()

		select {
		case <-p.workerDone:
		case <-timer.C:
			p.cancel()
			<-p.workerDone
		}

		p.cancel()
		if p.ownsClient && p.client != nil {
			p.client.Close()
		}
	})
	return nil
}

func (p *ValkeyPublisher) run() {
	defer close(p.workerDone)
	for msg := range p.ch {
		if p.ctx.Err() != nil {
			return
		}
		p.publishOne(msg)
	}
}

func (p *ValkeyPublisher) publishOne(msg publishMessage) {
	if p.client == nil {
		return
	}

	payload, err := json.Marshal(msg.event)
	if err != nil {
		p.log.Error(err, "failed to marshal pubsub event",
			"channel", msg.channel,
			"type", msg.event.Type,
		)
		return
	}

	pubCtx, cancel := context.WithTimeout(p.ctx, p.publishTimeout)
	defer cancel()

	cmd := p.client.B().Publish().Channel(msg.channel).Message(string(payload)).Build()
	if err := p.client.Do(pubCtx, cmd).Error(); err != nil {
		p.log.V(1).Info("failed to publish event to valkey",
			"channel", msg.channel,
			"type", msg.event.Type,
			"error", err.Error(),
		)
	}
}
