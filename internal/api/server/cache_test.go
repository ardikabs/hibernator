/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valkey-io/valkey-go"
)

// recordingValkeyClient records every Do call. Only B and Do are exercised by
// ValkeyViewCache writes; the embedded nil interface panics on anything else.
type recordingValkeyClient struct {
	valkey.Client
	builder valkey.Builder
	calls   [][]string
}

func newRecordingValkeyClient(t *testing.T) *recordingValkeyClient {
	t.Helper()
	// The client is only a source of command builders. Its dial is stubbed to
	// fail, so NewClient reports that failure while still returning the client
	// whose builder the recorder needs; a zero valkey.Builder panics.
	dummy, _ := valkey.NewClient(valkey.ClientOption{
		InitAddress:       []string{"127.0.0.1:6379"},
		ForceSingleClient: true,
		DisableCache:      true,
		DialCtxFn: func(context.Context, string, *net.Dialer, *tls.Config) (net.Conn, error) {
			return nil, errors.New("recording client does not dial")
		},
	})
	require.NotNil(t, dummy)
	t.Cleanup(dummy.Close)
	return &recordingValkeyClient{builder: dummy.B()}
}

func (c *recordingValkeyClient) B() valkey.Builder { return c.builder }

func (c *recordingValkeyClient) Do(_ context.Context, cmd valkey.Completed) valkey.ValkeyResult {
	c.calls = append(c.calls, append([]string(nil), cmd.Commands()...))
	if cmd.Commands()[0] == "GET" {
		return valkey.NewErrorResult(errors.New("epoch GET must not be issued by SetForEpoch"))
	}
	return valkey.ValkeyResult{}
}

func TestValkeyViewCacheSetForEpochWritesPinnedEpochKey(t *testing.T) {
	rc := newRecordingValkeyClient(t)
	vc, err := NewValkeyViewCache(rc)
	require.NoError(t, err)

	require.NoError(t, vc.SetForEpoch(context.Background(), 7, "status-board:raw", []byte("payload"), 5*time.Second))

	require.Len(t, rc.calls, 1, "SetForEpoch must not re-read the epoch")
	assert.Equal(t, []string{"SET", "hibernator:view:v7:status-board:raw", "payload", "PX", "5000"}, rc.calls[0])
}

func TestValkeyViewCacheSetForEpochDefaultsTTL(t *testing.T) {
	rc := newRecordingValkeyClient(t)
	vc, err := NewValkeyViewCache(rc)
	require.NoError(t, err)

	require.NoError(t, vc.SetForEpoch(context.Background(), 0, "k", []byte("v"), 0))

	require.Len(t, rc.calls, 1)
	assert.Equal(t, []string{"SET", "hibernator:view:v0:k", "v", "PX", "30000"}, rc.calls[0])
}
