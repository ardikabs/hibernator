/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package httpclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	retryablehttp "github.com/hashicorp/go-retryablehttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fastCfg keeps retry waits in the millisecond range so tests never sleep for
// real backoff.
func fastCfg(retryMax int) Config {
	return Config{
		RetryMax:     retryMax,
		RetryWaitMin: time.Millisecond,
		RetryWaitMax: 5 * time.Millisecond,
	}
}

func newFactory() *Factory { return NewFactory(logr.Discard(), Config{}) }

func TestNew_RetriesOn5xxUpToRetryMax(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newFactory().New(fastCfg(3))
	resp, err := c.Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}

	require.Error(t, err, "retryablehttp's default error handler reports exhaustion as an error")
	assert.Contains(t, err.Error(), "giving up after 4 attempt(s)")
	assert.EqualValues(t, 4, hits.Load(), "1 initial attempt + RetryMax retries")
}

func TestNew_RetriesOn429ThenSucceeds(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := newFactory().New(fastCfg(5))
	resp, err := c.Get(srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.EqualValues(t, 3, hits.Load())
}

func TestNew_DoesNotRetry404(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := newFactory().New(fastCfg(5))
	resp, err := c.Get(srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.EqualValues(t, 1, hits.Load())
}

func TestNew_NoRetry(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	cfg := fastCfg(5)
	cfg.NoRetry = true
	resp, err := newFactory().New(cfg).Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}

	require.Error(t, err)
	assert.EqualValues(t, 1, hits.Load(), "NoRetry must win over RetryMax")
}

func TestNew_WrapTransportSeesEveryAttempt(t *testing.T) {
	var hits, wrapped atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) <= 2 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := fastCfg(5)
	cfg.WrapTransport = func(next http.RoundTripper) http.RoundTripper {
		return roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			wrapped.Add(1)
			return next.RoundTrip(r)
		})
	}
	resp, err := newFactory().New(cfg).Get(srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.EqualValues(t, 3, hits.Load())
	assert.EqualValues(t, 3, wrapped.Load(), "wrapper sits inside the retry loop, so it sees each attempt")
}

func TestNew_ResponseHookSeesEveryResponse(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	var mu sync.Mutex
	var codes []int
	cfg := fastCfg(3)
	cfg.ResponseHook = func(r *http.Response) {
		mu.Lock()
		defer mu.Unlock()
		codes = append(codes, r.StatusCode)
	}
	resp, err := newFactory().New(cfg).Get(srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []int{http.StatusTooManyRequests, http.StatusOK}, codes)
}

func TestNew_PerAttemptTimeout(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			// Hold the first attempt past the timeout, but release as soon as
			// the client gives up so srv.Close does not block.
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := fastCfg(3)
	// 300ms leaves the (instant) second attempt a wide margin on a loaded
	// runner; the first attempt blocks until this deadline fires.
	cfg.Timeout = 300 * time.Millisecond
	resp, err := newFactory().New(cfg).Get(srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.EqualValues(t, 2, hits.Load(), "first attempt times out, second succeeds")
}

func TestNew_NoTimeoutAllowsSlowBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Headers go out immediately; the body then trickles for ~360ms, so
		// the 200ms factory-default deadline fires with ~160ms of body left.
		w.WriteHeader(http.StatusOK)
		for i := 0; i < 3; i++ {
			_, _ = w.Write([]byte("chunk"))
			w.(http.Flusher).Flush()
			time.Sleep(120 * time.Millisecond)
		}
	}))
	defer srv.Close()

	f := NewFactory(logr.Discard(), Config{Timeout: 200 * time.Millisecond, RetryMax: 1, RetryWaitMin: time.Millisecond, RetryWaitMax: 5 * time.Millisecond})

	resp, err := f.New(Config{Timeout: NoTimeout}).Get(srv.URL)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	assert.Equal(t, "chunkchunkchunk", string(body))

	resp, err = f.New(Config{}).Get(srv.URL)
	require.NoError(t, err, "headers arrive before the deadline; only the body read should fail")
	_, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Error(t, err, "the inherited 200ms timeout must cut the slow body")
}

func TestNew_ContextCancelStopsRetriesPromptly(t *testing.T) {
	var hits atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		cancel() // cancel while the client is about to enter its (long) backoff
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	// With a 10s backoff, returning in well under 2s can only happen if the
	// cancel interrupted the wait; it proves the backoff honours the context,
	// not that cancellation is instantaneous.
	cfg := Config{RetryMax: 5, RetryWaitMin: 10 * time.Second, RetryWaitMax: 10 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	require.NoError(t, err)

	start := time.Now()
	resp, err := newFactory().New(cfg).Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}

	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), 2*time.Second)
	assert.EqualValues(t, 1, hits.Load())
}

func TestNew_RetriesPOSTWithBody(t *testing.T) {
	const payload = `{"hello":"world"}`
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		n := len(bodies)
		mu.Unlock()
		if n <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	resp, err := newFactory().New(fastCfg(5)).Post(srv.URL, "application/json", strings.NewReader(payload))
	require.NoError(t, err)
	defer resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{payload, payload, payload}, bodies)
}

func TestNew_DefaultsAndOverrides(t *testing.T) {
	always := func(context.Context, *http.Response, error) (bool, error) { return true, nil }
	backoff := func(time.Duration, time.Duration, int, *http.Response) time.Duration { return 0 }

	tests := []struct {
		name         string
		defaults     Config
		use          Config
		wantMax      int
		wantMin      time.Duration
		wantWaitMax  time.Duration
		wantTimeout  time.Duration
		wantCustomCR bool
		wantCustomBO bool
	}{
		{
			name:        "built-in defaults",
			wantMax:     3,
			wantMin:     time.Second,
			wantWaitMax: 30 * time.Second,
			wantTimeout: 30 * time.Second,
		},
		{
			name:        "factory defaults override built-ins",
			defaults:    Config{RetryMax: 10, RetryWaitMin: 2 * time.Second, RetryWaitMax: 40 * time.Second, Timeout: 5 * time.Second},
			wantMax:     10,
			wantMin:     2 * time.Second,
			wantWaitMax: 40 * time.Second,
			wantTimeout: 5 * time.Second,
		},
		{
			name:        "per-use overrides factory defaults field by field",
			defaults:    Config{RetryMax: 10, RetryWaitMin: 2 * time.Second, RetryWaitMax: 40 * time.Second, Timeout: 5 * time.Second},
			use:         Config{RetryMax: 1, Timeout: 7 * time.Second},
			wantMax:     1,
			wantMin:     2 * time.Second,
			wantWaitMax: 40 * time.Second,
			wantTimeout: 7 * time.Second,
		},
		{
			name:        "NoRetry wins over any RetryMax",
			defaults:    Config{RetryMax: 10},
			use:         Config{RetryMax: 4, NoRetry: true},
			wantMax:     0,
			wantMin:     time.Second,
			wantWaitMax: 30 * time.Second,
			wantTimeout: 30 * time.Second,
		},
		{
			name:        "NoRetry in factory defaults still wins over a per-use RetryMax",
			defaults:    Config{NoRetry: true},
			use:         Config{RetryMax: 4},
			wantMax:     0,
			wantMin:     time.Second,
			wantWaitMax: 30 * time.Second,
			wantTimeout: 30 * time.Second,
		},
		{
			name:        "negative timeout disables the per-attempt deadline",
			defaults:    Config{Timeout: 5 * time.Second},
			use:         Config{Timeout: NoTimeout},
			wantMax:     3,
			wantMin:     time.Second,
			wantWaitMax: 30 * time.Second,
			wantTimeout: 0,
		},
		{
			name:        "RetryWaitMax is clamped up when an override raises only RetryWaitMin",
			use:         Config{RetryWaitMin: time.Minute},
			wantMax:     3,
			wantMin:     time.Minute,
			wantWaitMax: time.Minute,
			wantTimeout: 30 * time.Second,
		},
		{
			name:         "custom CheckRetry and Backoff are used",
			use:          Config{CheckRetry: always, Backoff: backoff},
			wantMax:      3,
			wantMin:      time.Second,
			wantWaitMax:  30 * time.Second,
			wantTimeout:  30 * time.Second,
			wantCustomCR: true,
			wantCustomBO: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rc := NewFactory(logr.Discard(), tt.defaults).build(tt.use)

			assert.Equal(t, tt.wantMax, rc.RetryMax)
			assert.Equal(t, tt.wantMin, rc.RetryWaitMin)
			assert.Equal(t, tt.wantWaitMax, rc.RetryWaitMax)
			assert.Equal(t, tt.wantTimeout, rc.HTTPClient.Timeout)
			require.NotNil(t, rc.CheckRetry)
			require.NotNil(t, rc.Backoff)
			assert.Nil(t, rc.ErrorHandler, "default error handler must be preserved")

			if tt.wantCustomCR {
				ok, _ := rc.CheckRetry(context.Background(), nil, nil)
				assert.True(t, ok, "custom CheckRetry says retry even for nil/nil, the default would not")
			}
			if tt.wantCustomBO {
				assert.Zero(t, rc.Backoff(time.Second, time.Minute, 3, nil))
			}
		})
	}
}

func TestNew_ClientShapeIsStandardClient(t *testing.T) {
	c := newFactory().New(Config{Timeout: 5 * time.Second})

	assert.Zero(t, c.Timeout, "the per-attempt deadline lives on the inner client, not the outer one")
	rt, ok := c.Transport.(*retryablehttp.RoundTripper)
	require.True(t, ok, "transport must be retryablehttp's RoundTripper, got %T", c.Transport)
	assert.Equal(t, 5*time.Second, rt.Client.HTTPClient.Timeout)
	_, isTransport := rt.Client.HTTPClient.Transport.(*http.Transport)
	assert.True(t, isTransport, "inner transport is BaseTransport() when nothing wraps it")
}

func TestNew_ClientsAreIndependent(t *testing.T) {
	f := newFactory()
	a, b := f.New(Config{}), f.New(Config{})

	assert.NotSame(t, a, b)
	assert.NotSame(t, a.Transport, b.Transport)
}

func TestNew_ConcurrentCallsAreSafe(t *testing.T) {
	f := NewFactory(logr.Discard(), Config{RetryMax: 2})

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NotNil(t, f.New(Config{Name: "x"}))
		}()
	}
	wg.Wait()
}

// Not parallel: it swaps the process-wide http.DefaultTransport.
func TestBaseTransport_FallbackKeepsSafeDefaults(t *testing.T) {
	orig := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = orig })
	http.DefaultTransport = roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("replaced by instrumentation")
	})

	tr := BaseTransport()

	require.NotNil(t, tr)
	assert.NotNil(t, tr.Proxy)
	assert.NotNil(t, tr.DialContext)
	assert.Equal(t, 90*time.Second, tr.IdleConnTimeout, "without it idle sockets of discarded clients never close")
	assert.Equal(t, 10*time.Second, tr.TLSHandshakeTimeout)
	assert.Equal(t, 100, tr.MaxIdleConns)
	assert.True(t, tr.ForceAttemptHTTP2)
	assert.Equal(t, time.Second, tr.ExpectContinueTimeout)
}

func TestBaseTransport_IsAFreshClone(t *testing.T) {
	a, b := BaseTransport(), BaseTransport()

	assert.NotSame(t, a, b)
	def, ok := http.DefaultTransport.(*http.Transport)
	require.True(t, ok)
	assert.NotSame(t, def, a)
	assert.NotNil(t, a.Proxy, "proxy-from-env must survive the clone")

	origIdle := def.MaxIdleConns
	a.MaxIdleConns = origIdle + 123
	assert.Equal(t, origIdle, def.MaxIdleConns, "mutating a clone must not leak into http.DefaultTransport")
	assert.Equal(t, origIdle, b.MaxIdleConns)
}

func TestLogger_ZeroLoggerIsSilentAndNonNil(t *testing.T) {
	l := newLeveledLogger(logr.Logger{}, "x")
	require.NotNil(t, l)

	assert.NotPanics(t, func() {
		l.Debug("d", "k", "v")
		l.Info("i", "k", "v")
		l.Warn("w", "k", "v")
		l.Error("e", "k", "v")
	})

	rc := NewFactory(logr.Logger{}, Config{}).build(Config{})
	assert.Nil(t, rc.Logger, "no logger configured keeps retryablehttp's own logger disabled")
}

type lineSink struct {
	mu    sync.Mutex
	lines []string
}

func (s *lineSink) log(prefix, args string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, prefix+" "+args)
}

func (s *lineSink) joined() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.lines, "\n")
}

func TestLogger_ConfiguredLoggerReceivesV1LineOnRetry(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	run := func(verbosity int) string {
		sink := &lineSink{}
		log := funcr.New(sink.log, funcr.Options{Verbosity: verbosity})
		hits.Store(0)
		cfg := fastCfg(3)
		cfg.Name = "unit"
		resp, err := NewFactory(log, Config{}).New(cfg).Get(srv.URL)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return sink.joined()
	}

	v1 := run(1)
	assert.Contains(t, v1, "retrying request")
	assert.Contains(t, v1, `"client"="unit"`)

	assert.Empty(t, run(0), "retry chatter is V(1) and must stay silent at V(0)")
}

func TestLogger_TransportErrorRetryIsV1NotErrorLevel(t *testing.T) {
	run := func(verbosity int) string {
		var calls atomic.Int32
		cfg := fastCfg(3)
		cfg.WrapTransport = func(http.RoundTripper) http.RoundTripper {
			return roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					return nil, errors.New("connection reset by peer")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
			})
		}
		sink := &lineSink{}
		log := funcr.New(sink.log, funcr.Options{Verbosity: verbosity})
		resp, err := NewFactory(log, Config{}).New(cfg).Get("http://example.invalid/")
		require.NoError(t, err)
		_ = resp.Body.Close()
		return sink.joined()
	}

	assert.Contains(t, run(1), "request failed", "the failed attempt is visible at V(1)")
	assert.Empty(t, run(0), "a retried-and-recovered transport error must not log at error level")
}

func TestNew_NilWrapTransportResultKeepsBaseTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := fastCfg(1)
	cfg.WrapTransport = func(http.RoundTripper) http.RoundTripper { return nil }
	c := newFactory().New(cfg)

	rt := c.Transport.(*retryablehttp.RoundTripper)
	inner, ok := rt.Client.HTTPClient.Transport.(*http.Transport)
	require.True(t, ok, "got %T", rt.Client.HTTPClient.Transport)
	assert.NotSame(t, http.DefaultTransport, inner)

	resp, err := c.Get(srv.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
}

// roundTripperFunc adapts a function to http.RoundTripper for test wrappers.
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
