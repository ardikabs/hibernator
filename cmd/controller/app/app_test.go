package app

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ardikabs/hibernator/internal/jobresources"
)

func TestLoadJobResources_InvalidFallsBackAndLogs(t *testing.T) {
	sink := &captureErrorSink{}
	profiles := loadJobResources(`{"default":`, logr.New(sink))

	defaults := jobresources.DefaultProfiles()
	require.Equal(t, defaults.HibernatePlan.Requests.Cpu().String(), profiles.HibernatePlan.Requests.Cpu().String())
	require.Equal(t, defaults.HibernatePlan.Requests.Memory().String(), profiles.HibernatePlan.Requests.Memory().String())
	require.Equal(t, defaults.HibernatePlan.Limits.Memory().String(), profiles.HibernatePlan.Limits.Memory().String())
	require.Equal(t, defaults.ConnectorProbe.Requests.Cpu().String(), profiles.ConnectorProbe.Requests.Cpu().String())
	require.Equal(t, defaults.ConnectorProbe.Requests.Memory().String(), profiles.ConnectorProbe.Requests.Memory().String())
	require.Equal(t, defaults.ConnectorProbe.Limits.Memory().String(), profiles.ConnectorProbe.Limits.Memory().String())
	require.Len(t, sink.errors, 1)
	assert.Contains(t, sink.errors[0].Error(), "decode runner job resources")
	assert.Equal(t, "invalid RUNNER_JOB_RESOURCES; using built-in defaults", sink.messages[0])
}

type captureErrorSink struct {
	errors   []error
	messages []string
}

func (s *captureErrorSink) Init(logr.RuntimeInfo)            {}
func (s *captureErrorSink) Enabled(int) bool                 { return true }
func (s *captureErrorSink) Info(int, string, ...interface{}) {}
func (s *captureErrorSink) Error(err error, msg string, _ ...interface{}) {
	s.errors = append(s.errors, err)
	s.messages = append(s.messages, msg)
}
func (s *captureErrorSink) WithValues(...interface{}) logr.LogSink { return s }
func (s *captureErrorSink) WithName(string) logr.LogSink           { return s }
