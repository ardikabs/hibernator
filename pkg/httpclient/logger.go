/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package httpclient

import (
	"github.com/go-logr/logr"
	retryablehttp "github.com/hashicorp/go-retryablehttp"
)

// leveledLogger adapts logr to retryablehttp.LeveledLogger. Retry chatter is
// routine in a healthy system (every 429, 5xx or reset connection produces
// lines), so every level is V(1) and only surfaces when verbose logging is
// requested.
type leveledLogger struct {
	log logr.Logger
}

var _ retryablehttp.LeveledLogger = leveledLogger{}

// newLeveledLogger never returns nil; a zero logr.Logger yields an adapter
// whose calls are no-ops, so callers can use it without a nil check.
func newLeveledLogger(log logr.Logger, name string) retryablehttp.LeveledLogger {
	if name != "" {
		log = log.WithValues("client", name)
	}
	return leveledLogger{log: log}
}

// Error is V(1) too: retryablehttp reports every failed attempt that got no
// response (connection reset, per-attempt timeout) at this level, and such
// attempts usually succeed on retry. The final failure is returned to the
// caller as an error, which is where it belongs.
func (l leveledLogger) Error(msg string, kv ...interface{}) { l.log.V(1).Info(msg, kv...) }
func (l leveledLogger) Info(msg string, kv ...interface{})  { l.log.V(1).Info(msg, kv...) }
func (l leveledLogger) Debug(msg string, kv ...interface{}) { l.log.V(1).Info(msg, kv...) }
func (l leveledLogger) Warn(msg string, kv ...interface{})  { l.log.V(1).Info(msg, kv...) }
