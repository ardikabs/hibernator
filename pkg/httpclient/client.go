/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package httpclient is the single place an http.Client is created in this
// module. Every client is a go-retryablehttp client, so no call site can end up
// with a retry-less default client; the policy test in policy_test.go enforces
// that the net/http client and transport primitives are touched only here.
package httpclient

import (
	"net/http"
	"time"

	"github.com/go-logr/logr"
	retryablehttp "github.com/hashicorp/go-retryablehttp"
)

// NoTimeout, as Config.Timeout, disables the per-attempt deadline. It exists
// because the inner client's Timeout also covers reading the response body, so
// streaming downloads must opt out and rely on the caller's context deadline.
// Zero cannot express this: it means "inherit".
const NoTimeout time.Duration = -1

// Built-in defaults, used when neither the factory defaults nor the per-use
// Config set a value.
const (
	defaultRetryMax     = 3
	defaultRetryWaitMin = 1 * time.Second
	defaultRetryWaitMax = 30 * time.Second
	defaultTimeout      = 30 * time.Second
)

// Config describes one client. Zero-valued fields mean "inherit": a per-use
// Config is overlaid on the Factory defaults, which are overlaid on the
// built-ins.
type Config struct {
	// Name labels log lines. Optional.
	Name string

	// Timeout is the per-ATTEMPT deadline on the inner client; the returned
	// client itself has no Timeout. Zero inherits; use NoTimeout to disable
	// it. The deadline covers reading the response body too, so a client
	// meant for long downloads must use NoTimeout.
	Timeout time.Duration

	// RetryMax is the number of retries after the first attempt.
	RetryMax int
	// NoRetry forces RetryMax to 0 regardless of any other setting, because
	// RetryMax 0 cannot override an inherited non-zero value.
	NoRetry bool

	RetryWaitMin time.Duration
	RetryWaitMax time.Duration

	// CheckRetry nil means retryablehttp.DefaultRetryPolicy.
	CheckRetry retryablehttp.CheckRetry
	// Backoff nil means retryablehttp.DefaultBackoff, which honours Retry-After.
	Backoff retryablehttp.Backoff

	// ResponseHook is called for every response of every attempt.
	ResponseHook func(*http.Response)

	// WrapTransport wraps the base transport. It runs inside the retry loop,
	// so every attempt passes through it (rate limiting, byte counting).
	WrapTransport func(http.RoundTripper) http.RoundTripper

	// Log receives retry diagnostics at V(1). The zero value disables logging.
	Log logr.Logger
}

// Factory builds clients that share a set of defaults. It is immutable after
// construction, so concurrent New calls are safe and the clients it returns
// are independent.
type Factory struct {
	log      logr.Logger
	defaults Config
}

// NewFactory is meant to be called once per binary at wiring time. log is the
// fallback for configs that carry no logger of their own.
func NewFactory(log logr.Logger, defaults Config) *Factory {
	return &Factory{log: log, defaults: defaults}
}

// New returns an *http.Client whose transport is retryablehttp's RoundTripper.
//
// Behaviour callers must know:
//   - After retries are exhausted, retryablehttp's default error handling
//     returns an error and a nil response, even when the last attempt got an
//     HTTP response (for example a 500).
//   - Only the phase up to response headers is retried; a body that fails
//     mid-stream is the caller's problem.
//   - Request bodies are buffered in full so they can be replayed.
//
// Each client owns an independent connection pool, so build a client once per
// use case and reuse it; do not call New per request.
func (f *Factory) New(c Config) *http.Client {
	return f.build(c).StandardClient()
}

// build is split out of New so tests can inspect the resulting settings.
func (f *Factory) build(c Config) *retryablehttp.Client {
	m := f.merge(c)

	// NewClient only supplies a fresh inner *http.Client to configure; its
	// pooled transport is replaced below.
	rc := retryablehttp.NewClient()
	rc.RetryMax = m.RetryMax
	rc.RetryWaitMin = m.RetryWaitMin
	rc.RetryWaitMax = m.RetryWaitMax
	rc.HTTPClient.Timeout = max(m.Timeout, 0)

	if m.CheckRetry != nil {
		rc.CheckRetry = m.CheckRetry
	}
	if m.Backoff != nil {
		rc.Backoff = m.Backoff
	}

	// retryablehttp's default logger writes to the stdlib logger; keep it off
	// unless a logr logger was supplied.
	rc.Logger = nil
	if m.Log.GetSink() != nil {
		rc.Logger = newLeveledLogger(m.Log, m.Name)
	}

	if hook := m.ResponseHook; hook != nil {
		rc.ResponseLogHook = func(_ retryablehttp.Logger, resp *http.Response) { hook(resp) }
	}

	var rt http.RoundTripper = BaseTransport()
	if m.WrapTransport != nil {
		// A nil result must not reach the inner client: a nil Transport makes
		// net/http fall back to http.DefaultTransport, silently bypassing the
		// base settings.
		if wrapped := m.WrapTransport(rt); wrapped != nil {
			rt = wrapped
		}
	}
	rc.HTTPClient.Transport = rt

	return rc
}

// merge overlays c on the factory defaults and fills remaining gaps with the
// built-ins.
func (f *Factory) merge(c Config) Config {
	m := f.defaults

	if c.Name != "" {
		m.Name = c.Name
	}
	if c.Timeout != 0 {
		m.Timeout = c.Timeout
	}
	if c.RetryMax != 0 {
		m.RetryMax = c.RetryMax
	}
	m.NoRetry = m.NoRetry || c.NoRetry
	if c.RetryWaitMin != 0 {
		m.RetryWaitMin = c.RetryWaitMin
	}
	if c.RetryWaitMax != 0 {
		m.RetryWaitMax = c.RetryWaitMax
	}
	if c.CheckRetry != nil {
		m.CheckRetry = c.CheckRetry
	}
	if c.Backoff != nil {
		m.Backoff = c.Backoff
	}
	if c.ResponseHook != nil {
		m.ResponseHook = c.ResponseHook
	}
	if c.WrapTransport != nil {
		m.WrapTransport = c.WrapTransport
	}
	if c.Log.GetSink() != nil {
		m.Log = c.Log
	}

	if m.Log.GetSink() == nil {
		m.Log = f.log
	}
	if m.Timeout == 0 {
		m.Timeout = defaultTimeout
	}
	if m.RetryMax == 0 {
		m.RetryMax = defaultRetryMax
	}
	if m.NoRetry {
		m.RetryMax = 0
	}
	if m.RetryWaitMin == 0 {
		m.RetryWaitMin = defaultRetryWaitMin
	}
	if m.RetryWaitMax == 0 {
		m.RetryWaitMax = defaultRetryWaitMax
	}
	// Overriding only one side of an inherited pair can invert it; an
	// inverted range would make the backoff computation meaningless.
	if m.RetryWaitMax < m.RetryWaitMin {
		m.RetryWaitMax = m.RetryWaitMin
	}
	return m
}
