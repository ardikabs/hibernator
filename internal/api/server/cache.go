/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"
)

const (
	valkeyEpochKey     = "hibernator:view:epoch"
	valkeyViewKeySpace = "hibernator:view"
)

// ViewCache caches serialized view payloads with O(1) epoch-based invalidation.
type ViewCache interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)
	// SetForEpoch stores data under an epoch the caller read before building
	// it. Pinning the epoch keeps a payload built from pre-mutation state from
	// landing under the epoch a concurrent mutation bumped to. There is
	// deliberately no Set that reads the epoch itself: that is the race this
	// method exists to close.
	SetForEpoch(ctx context.Context, epoch int64, key string, data []byte, ttl time.Duration) error
	BumpEpoch(ctx context.Context) error
	Epoch(ctx context.Context) (int64, error)
	Ping(ctx context.Context) error
	Enabled() bool
	Close() error
}

// NoopViewCache is a disabled ViewCache used when Valkey is unconfigured.
type NoopViewCache struct{}

var _ ViewCache = NoopViewCache{}

func (NoopViewCache) Get(context.Context, string) ([]byte, bool, error) { return nil, false, nil }
func (NoopViewCache) SetForEpoch(context.Context, int64, string, []byte, time.Duration) error {
	return nil
}
func (NoopViewCache) BumpEpoch(context.Context) error      { return nil }
func (NoopViewCache) Epoch(context.Context) (int64, error) { return 0, nil }
func (NoopViewCache) Ping(context.Context) error           { return nil }
func (NoopViewCache) Enabled() bool                        { return false }
func (NoopViewCache) Close() error                         { return nil }

// ValkeyViewCache implements ViewCache on top of valkey.Client using an integer
// epoch key incremented whenever watched Kubernetes resources change.
type ValkeyViewCache struct {
	client     valkey.Client
	ownsClient bool
}

var _ ViewCache = (*ValkeyViewCache)(nil)

// NewValkeyViewCache creates a ValkeyViewCache wrapping an existing valkey.Client.
func NewValkeyViewCache(client valkey.Client) (*ValkeyViewCache, error) {
	if client == nil {
		return nil, errors.New("valkey client must not be nil")
	}
	return &ValkeyViewCache{client: client}, nil
}

// DialValkeyViewCache connects to addr and returns a ValkeyViewCache that owns its client.
func DialValkeyViewCache(addr string) (*ValkeyViewCache, error) {
	if addr == "" {
		return nil, errors.New("valkey address must not be empty")
	}
	c, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}})
	if err != nil {
		return nil, fmt.Errorf("create valkey view cache client: %w", err)
	}
	return &ValkeyViewCache{client: c, ownsClient: true}, nil
}

func (c *ValkeyViewCache) Enabled() bool { return true }

func (c *ValkeyViewCache) Ping(ctx context.Context) error {
	return c.client.Do(ctx, c.client.B().Ping().Build()).Error()
}

func (c *ValkeyViewCache) Epoch(ctx context.Context) (int64, error) {
	res := c.client.Do(ctx, c.client.B().Get().Key(valkeyEpochKey).Build())
	if err := res.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return 0, nil
		}
		return 0, err
	}
	raw, err := res.ToString()
	if err != nil {
		return 0, err
	}
	epoch, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse view cache epoch %q: %w", raw, err)
	}
	return epoch, nil
}

func (c *ValkeyViewCache) BumpEpoch(ctx context.Context) error {
	return c.client.Do(ctx, c.client.B().Incr().Key(valkeyEpochKey).Build()).Error()
}

func (c *ValkeyViewCache) Get(ctx context.Context, key string) ([]byte, bool, error) {
	epoch, err := c.Epoch(ctx)
	if err != nil {
		return nil, false, err
	}
	scopedKey := formatViewCacheKey(epoch, key)
	res := c.client.Do(ctx, c.client.B().Get().Key(scopedKey).Build())
	if err := res.Error(); err != nil {
		if valkey.IsValkeyNil(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	b, err := res.AsBytes()
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (c *ValkeyViewCache) SetForEpoch(ctx context.Context, epoch int64, key string, data []byte, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	scopedKey := formatViewCacheKey(epoch, key)
	return c.client.Do(ctx,
		c.client.B().Set().Key(scopedKey).Value(valkey.BinaryString(data)).Px(ttl).Build(),
	).Error()
}

func (c *ValkeyViewCache) Close() error {
	if c.ownsClient && c.client != nil {
		c.client.Close()
	}
	return nil
}

func formatViewCacheKey(epoch int64, key string) string {
	return fmt.Sprintf("%s:v%d:%s", valkeyViewKeySpace, epoch, key)
}
