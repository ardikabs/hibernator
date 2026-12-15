/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package httpclient

import (
	"net"
	"net/http"
	"time"
)

// BaseTransport returns a fresh clone of http.DefaultTransport so callers keep
// the stdlib's tuned behaviour (HTTP(S)_PROXY from the environment, dial
// timeout, keep-alive, idle-connection limits) without sharing, and therefore
// without being able to mutate, the process-wide transport.
//
// This is the only place in the module allowed to touch http.DefaultTransport.
func BaseTransport() *http.Transport {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	// Something replaced DefaultTransport with a non-*http.Transport (APM or
	// instrumentation libraries, HTTP mocks), so it cannot be cloned. Proxy
	// is not the only setting worth keeping: a bare Transport has no idle
	// timeout, and since every Factory.New builds its own transport, each
	// discarded client would leak idle sockets forever. These values mirror
	// the stdlib's DefaultTransport.
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}
