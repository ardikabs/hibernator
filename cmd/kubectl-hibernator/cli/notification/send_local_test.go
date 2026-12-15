/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package notification

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"

	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/common"
	"github.com/ardikabs/hibernator/pkg/httpclient"
)

func testRootOptions() *common.RootOptions {
	return &common.RootOptions{
		Namespace:   "test-ns",
		HTTPClients: httpclient.NewFactory(logr.Discard(), httpclient.Config{}),
	}
}

const localPlanYAML = `apiVersion: hibernator.ardikabs.com/v1alpha1
kind: HibernatePlan
metadata:
  name: local-plan
  namespace: test-ns
spec:
  schedule:
    timezone: UTC
    offHours:
      - start: "20:00"
        end: "06:00"
        daysOfWeek: ["MON"]
  execution:
    strategy:
      type: Parallel
  behavior:
    mode: Strict
  targets:
    - name: db
      type: noop
      connectorRef:
        kind: CloudProvider
        name: test
`

func TestRunSendLocalDryRun(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "sink.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"url":"https://example.invalid/hook"}`), 0600))
	planPath := filepath.Join(dir, "plan.yaml")
	require.NoError(t, os.WriteFile(planPath, []byte(localPlanYAML), 0600))

	ctx, buf := testCtx()
	opts := &sendOptions{
		root:       testRootOptions(),
		event:      "Success",
		sinkType:   "webhook",
		configFile: configPath,
		planFile:   planPath,
		dryRun:     true,
	}
	require.NoError(t, runSend(ctx, opts, ""))
	require.Contains(t, buf.String(), "Success")
}

func TestRunSendLocalDryRunNormalizesEventCase(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "sink.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"url":"https://example.invalid/hook"}`), 0600))
	planPath := filepath.Join(dir, "plan.yaml")
	require.NoError(t, os.WriteFile(planPath, []byte(localPlanYAML), 0600))

	ctx, buf := testCtx()
	opts := &sendOptions{
		root:       testRootOptions(),
		event:      "failure",
		sinkType:   "webhook",
		configFile: configPath,
		planFile:   planPath,
		dryRun:     true,
	}
	require.NoError(t, runSend(ctx, opts, ""))
	// Lowercase input renders with the canonical event name.
	require.Contains(t, buf.String(), "Failure")
}

func TestRunSendLocalUsesInjectedFactory(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "sink.json")
	require.NoError(t, os.WriteFile(configPath, []byte(fmt.Sprintf(`{"url":%q}`, srv.URL)), 0600))
	planPath := filepath.Join(dir, "plan.yaml")
	require.NoError(t, os.WriteFile(planPath, []byte(localPlanYAML), 0600))

	ctx, _ := testCtx()
	opts := &sendOptions{
		root:       testRootOptions(),
		event:      "Success",
		sinkType:   "webhook",
		configFile: configPath,
		planFile:   planPath,
	}
	require.NoError(t, runSend(ctx, opts, ""))
	require.Equal(t, int32(1), hits.Load())
}

func TestRunSendLocalPanicsWithoutHTTPClients(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "sink.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"url":"https://example.invalid/hook"}`), 0600))
	planPath := filepath.Join(dir, "plan.yaml")
	require.NoError(t, os.WriteFile(planPath, []byte(localPlanYAML), 0600))

	ctx, _ := testCtx()
	opts := &sendOptions{
		root:       &common.RootOptions{Namespace: "test-ns"},
		event:      "Success",
		sinkType:   "webhook",
		configFile: configPath,
		planFile:   planPath,
		dryRun:     true,
	}
	require.Panics(t, func() {
		_ = runSend(ctx, opts, "")
	})
}

func TestRunSendRejectsBadEvent(t *testing.T) {
	ctx, _ := testCtx()
	opts := &sendOptions{root: testRootOptions(), event: "bogus"}
	require.ErrorContains(t, runSend(ctx, opts, ""), "invalid event")
}

func TestRunSendLocalRejectsPlanFlag(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "sink.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{}`), 0600))

	ctx, _ := testCtx()
	opts := &sendOptions{
		root:       testRootOptions(),
		event:      "Success",
		sinkType:   "webhook",
		configFile: configPath,
		planName:   "p",
		dryRun:     true,
	}
	require.ErrorContains(t, runSend(ctx, opts, ""), "--plan requires cluster access")
}
