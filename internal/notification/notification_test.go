/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package notification

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/ardikabs/hibernator/pkg/httpclient"
	"github.com/ardikabs/hibernator/pkg/ratelimit"
)

func TestNew_PanicsWithoutFactoryWhenDefaultSinksEnabled(t *testing.T) {
	cl := fake.NewClientBuilder().Build()

	assert.PanicsWithValue(t,
		"notification: WithHTTPClientFactory is required when default sinks are enabled",
		func() { New(logr.Discard(), cl) })
}

func TestNew_NoFactoryNeededWhenDefaultSinksDisabled(t *testing.T) {
	cl := fake.NewClientBuilder().Build()

	assert.NotPanics(t, func() {
		inst := New(logr.Discard(), cl, DisableDefaultSinks())
		assert.NotNil(t, inst.Notifier)
		assert.NotNil(t, inst.Runnable)
	})
}

func TestNew_BuildsDefaultSinksFromFactory(t *testing.T) {
	cl := fake.NewClientBuilder().Build()
	factory := httpclient.NewFactory(logr.Discard(), httpclient.Config{})

	assert.NotPanics(t, func() {
		New(logr.Discard(), cl, WithHTTPClientFactory(factory))
	})
}

// The scenario uses 429 + "Retry-After: 0" rather than 5xx: the notification
// client's backoff (1s-30s) is deliberately not configurable, and Retry-After
// is the one input DefaultBackoff honours verbatim, so the retries happen
// immediately and the test never sleeps.
func TestNotificationClient_RetriesAndRateLimits(t *testing.T) {
	var hits atomic.Int32
	var (
		mu     sync.Mutex
		bodies []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		if hits.Add(1) <= 2 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	registry := ratelimit.NewRegistry()
	t.Cleanup(registry.Close)
	factory := httpclient.NewFactory(logr.Discard(), httpclient.Config{})
	client := newSinkClient(factory, logr.Discard(), registry)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = ratelimit.WithRateLimit(ctx, "notification-test-key", ratelimit.Config{Rate: 1000, Unit: time.Second, Burst: 10})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(`{"k":"v"}`))
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.EqualValues(t, 3, hits.Load(), "two 429s then success is exactly three requests")
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{`{"k":"v"}`, `{"k":"v"}`, `{"k":"v"}`}, bodies, "the POST body is replayed on every retry")
	assert.True(t, registry.HasKey("notification-test-key"),
		"the request must pass through the rate-limit transport")
}
