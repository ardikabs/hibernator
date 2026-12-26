/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package app tests the runner execution pipeline using a fakeExecutor and a
// controller-runtime in-memory fake client.  No envtest binaries or real
// kubeconfig are required: tests run as ordinary `go test` unit tests.
//
// The executor contract (Shutdown / WakeUp semantics) is intentionally NOT
// exercised here; that belongs in each executor's own unit tests.  What we
// verify is the runner's orchestration layer:
//   - restore data accumulation and flush on Shutdown
//   - empty restore-point guarantee when a no-op Shutdown emits no keys
//   - restore data loading and delivery to the executor on Wakeup
//   - error propagation when the executor or pipeline step fails
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/ardikabs/hibernator/pkg/httpclient"
)

// ----------------------------------------------------------------------------
// fakeExecutor – fully controllable executor for pipeline tests
// ----------------------------------------------------------------------------

// fakeExecutor records every call made to it and allows callers to inject
// pre-canned errors or restore-data emissions.
type fakeExecutor struct {
	typeVal     string
	validateErr error
	shutdownErr error
	wakeupErr   error

	// restoreKeysToEmit: if non-nil, Shutdown will call spec.ReportStateCallback
	// once per entry, simulating an executor that emits restore state.
	restoreKeysToEmit map[string]any

	// Captured during execution for use in assertions.
	shutdownCalled  bool
	wakeupCalled    bool
	receivedRestore executor.RestoreData
}

func (f *fakeExecutor) Type() string                   { return f.typeVal }
func (f *fakeExecutor) Validate(_ executor.Spec) error { return f.validateErr }

func (f *fakeExecutor) Shutdown(_ context.Context, _ logr.Logger, spec executor.Spec) (*executor.Result, error) {
	f.shutdownCalled = true
	if spec.ReportStateCallback != nil {
		for k, v := range f.restoreKeysToEmit {
			if err := spec.ReportStateCallback(k, v); err != nil {
				return nil, fmt.Errorf("save restore data for %s: %w", k, err)
			}
		}
	}
	if f.shutdownErr != nil {
		return nil, f.shutdownErr
	}
	return &executor.Result{Message: "fake shutdown completed"}, nil
}

func (f *fakeExecutor) WakeUp(_ context.Context, _ logr.Logger, _ executor.Spec, rd executor.RestoreData) (*executor.Result, error) {
	f.wakeupCalled = true
	f.receivedRestore = rd
	if f.wakeupErr != nil {
		return nil, f.wakeupErr
	}
	return &executor.Result{Message: "fake wakeup completed"}, nil
}

// ----------------------------------------------------------------------------
// Test helpers
// ----------------------------------------------------------------------------

// newTestRunner builds a runner with an in-memory fake client and an injected
// executor registry – no kubeconfig resolution or real executor factory.
// Any client.Object values in preloaded are seeded into the fake store.
func newTestRunner(cfg *Config, fakeExec *fakeExecutor, preloaded ...client.Object) (*runner, client.Client) {
	reg := executor.NewRegistry()
	reg.Register(fakeExec)

	// Reuse the package-level scheme (already has corev1 + hibernatorv1alpha1).
	fc := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(preloaded...).
		Build()

	return &runner{
		cfg:        cfg,
		log:        logr.Discard(),
		restoreMgr: restore.NewManager(fc, logr.Discard()),
		registry:   reg,
		// streamClient nil  → no streaming, reportProgress/reportCompletion log-only
	}, fc
}

// baseConfig returns a minimal Config for the given operation and executor type.
// ConnectorKind is intentionally empty so buildExecutorSpec skips all API lookups.
func baseConfig(operation, executorType string) *Config {
	return &Config{
		Operation:     operation,
		TargetType:    executorType,
		Target:        "my-target",
		Plan:          "test-plan",
		Namespace:     "default",
		ExecutionID:   "exec-001",
		ConnectorKind: "", // skip CloudProvider / K8SCluster resolution
	}
}

// restoreCM builds a ConfigMap that pre-seeds restore data for "my-target"
// under plan "test-plan" in namespace "default".
func restoreCM(t *testing.T, state map[string]any) *corev1.ConfigMap {
	t.Helper()
	data := restore.Data{
		Target:   "my-target",
		Executor: "fake",
		Version:  1,
		IsLive:   true,
		State:    state,
	}
	dataBytes, err := json.Marshal(data)
	require.NoError(t, err)
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "hibernator-restore-test-plan",
			Namespace: "default",
		},
		Data: map[string]string{
			"my-target.json": string(dataBytes),
		},
	}
}

// readRestoreData retrieves and unmarshals the restore.Data written to the fake
// client's ConfigMap by a Shutdown run.
func readRestoreData(t *testing.T, fc client.Client) restore.Data {
	t.Helper()
	cm := &corev1.ConfigMap{}
	err := fc.Get(context.Background(), client.ObjectKey{
		Namespace: "default",
		Name:      "hibernator-restore-test-plan",
	}, cm)
	require.NoError(t, err, "restore ConfigMap should exist after shutdown")

	require.Contains(t, cm.Data, "my-target.json", "restore data key must be present")
	var rd restore.Data
	require.NoError(t, json.Unmarshal([]byte(cm.Data["my-target.json"]), &rd))
	return rd
}

// ----------------------------------------------------------------------------
// Tests
// ----------------------------------------------------------------------------

// TestRunner_Shutdown_WritesRestorePoint verifies that when an executor emits
// restore keys via spec.ReportStateCallback, flush persists them to a ConfigMap.
func TestRunner_Shutdown_WritesRestorePoint(t *testing.T) {
	fakeExec := &fakeExecutor{
		typeVal: "fake",
		restoreKeysToEmit: map[string]any{
			"instance-1": map[string]any{"minSize": 0, "maxSize": 3},
			"instance-2": map[string]any{"minSize": 0, "maxSize": 5},
		},
	}
	r, fc := newTestRunner(baseConfig("shutdown", "fake"), fakeExec)

	_, runErr := r.run(context.Background())
	require.NoError(t, runErr)

	assert.True(t, fakeExec.shutdownCalled)

	rd := readRestoreData(t, fc)
	assert.True(t, rd.IsLive)
	assert.Contains(t, rd.State, "instance-1")
	assert.Contains(t, rd.State, "instance-2")
}

// TestRunner_Shutdown_NoOp_WritesEmptyRestorePoint verifies that when an
// executor never calls spec.ReportStateCallback, flush still writes an empty but
// valid restore point.  This prevents a subsequent wakeup from failing with
// "no restore data found".
func TestRunner_Shutdown_NoOp_WritesEmptyRestorePoint(t *testing.T) {
	// Executor does nothing — zero restore keys emitted.
	fakeExec := &fakeExecutor{typeVal: "fake"}
	r, fc := newTestRunner(baseConfig("shutdown", "fake"), fakeExec)

	_, runErr := r.run(context.Background())
	require.NoError(t, runErr)
	assert.True(t, fakeExec.shutdownCalled)

	rd := readRestoreData(t, fc)
	assert.True(t, rd.IsLive, "empty restore point should be marked IsLive")
	assert.Empty(t, rd.State, "empty restore point should have empty State")
}

// TestRunner_Wakeup_ReadsRestorePoint verifies that the runner loads restore
// data from the ConfigMap and passes it to the executor's WakeUp method.
func TestRunner_Wakeup_ReadsRestorePoint(t *testing.T) {
	state := map[string]any{
		"instance-1": map[string]any{"desiredCapacity": float64(3)},
	}
	fakeExec := &fakeExecutor{typeVal: "fake"}
	r, _ := newTestRunner(baseConfig("wakeup", "fake"), fakeExec, restoreCM(t, state))

	_, runErr := r.run(context.Background())
	require.NoError(t, runErr)

	assert.True(t, fakeExec.wakeupCalled)
	assert.True(t, fakeExec.receivedRestore.IsLive)
	require.Contains(t, fakeExec.receivedRestore.Data, "instance-1",
		"restore data should contain the key written during shutdown")
}

// TestRunner_Wakeup_EmptyRestorePoint_Succeeds verifies that a wakeup
// succeeds even when the restore point has nil State (the no-op shutdown case).
// The executor receives an empty Data map and is expected to handle it gracefully.
func TestRunner_Wakeup_EmptyRestorePoint_Succeeds(t *testing.T) {
	fakeExec := &fakeExecutor{typeVal: "fake"}
	// Pre-seed the empty restore point that a no-op shutdown would have written.
	r, _ := newTestRunner(baseConfig("wakeup", "fake"), fakeExec, restoreCM(t, nil))

	_, runErr := r.run(context.Background())
	require.NoError(t, runErr)

	assert.True(t, fakeExec.wakeupCalled)
	assert.Empty(t, fakeExec.receivedRestore.Data,
		"empty restore point should yield an empty (not nil) Data map")
}

// TestRunner_Shutdown_ExecutorError_ReturnsError verifies that when the
// executor's Shutdown method returns an error, run() surfaces it.
func TestRunner_Shutdown_ExecutorError_ReturnsError(t *testing.T) {
	fakeExec := &fakeExecutor{
		typeVal:     "fake",
		shutdownErr: fmt.Errorf("disk full: cannot proceed"),
	}
	r, _ := newTestRunner(baseConfig("shutdown", "fake"), fakeExec)

	_, err := r.run(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disk full")
	assert.True(t, fakeExec.shutdownCalled)
}

// TestRunner_Wakeup_MissingRestoreData_ReturnsSuccessNoOp verifies that wakeup
// succeeds as a no-op when no ConfigMap / restore data exists for the target.
// This is important for revert operations where some targets failed to hibernate.
func TestRunner_Wakeup_MissingRestoreData_ReturnsSuccessNoOp(t *testing.T) {
	fakeExec := &fakeExecutor{typeVal: "fake"}
	// No preloaded ConfigMap.
	r, _ := newTestRunner(baseConfig("wakeup", "fake"), fakeExec)

	result, err := r.run(context.Background())
	require.NoError(t, err)
	assert.NotNil(t, result)
	assert.Contains(t, result.Message, "no restore data")
	assert.False(t, fakeExec.wakeupCalled, "WakeUp should not be called when restore data is missing")
}

// TestRunner_UnknownExecutorType_ReturnsError verifies that requesting an
// executor type not in the registry returns a descriptive error immediately.
func TestRunner_UnknownExecutorType_ReturnsError(t *testing.T) {
	fakeExec := &fakeExecutor{typeVal: "fake"}
	// Config requests "nonexistent", but only "fake" is registered.
	r, _ := newTestRunner(baseConfig("shutdown", "nonexistent"), fakeExec)

	_, err := r.run(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "executor not found")
}

// TestRunner_Wakeup_ExcludesMarkedResources verifies the runner normalization
// contract: operator-excluded entries never reach the executor (Data holds
// only eligible keys), are reported via Skipped, and are counted in the
// result message.
func TestRunner_Wakeup_ExcludesMarkedResources(t *testing.T) {
	data := restore.Data{
		Target:   "my-target",
		Executor: "fake",
		Version:  1,
		IsLive:   true,
		State: map[string]any{
			"keep": "valueKeep",
			"drop": "valueDrop",
		},
		Status: map[string]restore.ResourceStatus{
			"drop": {Excluded: true},
		},
	}
	dataBytes, err := json.Marshal(data)
	require.NoError(t, err)
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "hibernator-restore-test-plan",
			Namespace: "default",
		},
		Data: map[string]string{"my-target.json": string(dataBytes)},
	}

	fakeExec := &fakeExecutor{typeVal: "fake"}
	r, _ := newTestRunner(baseConfig("wakeup", "fake"), fakeExec, cm)

	result, runErr := r.run(context.Background())
	require.NoError(t, runErr)
	require.True(t, fakeExec.wakeupCalled)

	assert.Contains(t, fakeExec.receivedRestore.Data, "keep")
	assert.NotContains(t, fakeExec.receivedRestore.Data, "drop",
		"excluded entries must be normalized away before the executor runs")
	assert.Equal(t, map[string]string{"drop": executor.SkipReasonExcluded}, fakeExec.receivedRestore.Skipped)
	assert.Contains(t, result.Message, "skipped 1 excluded resource(s)")
}

func TestNewStreamingWebhookHTTPClient(t *testing.T) {
	factory := httpclient.NewFactory(logr.Discard(), httpclient.Config{})
	hc := newStreamingWebhookHTTPClient(factory, logr.Discard())
	require.NotNil(t, hc)
	require.NotNil(t, hc.Transport)
	assert.NotSame(t, http.DefaultTransport, hc.Transport)
}

func TestRunner_Wakeup_PartialWakeupPreservesLiveRestorePointAndCycleLock(t *testing.T) {
	data := restore.Data{
		Target:   "my-target",
		Executor: "fake",
		Version:  1,
		IsLive:   true,
		CycleID:  "cyc-base",
		State: map[string]any{
			"i-01": map[string]any{"instanceId": "i-01", "wasRunning": true},
			"i-02": map[string]any{"instanceId": "i-02", "wasRunning": true},
			"i-03": map[string]any{"instanceId": "i-03", "wasRunning": true},
		},
	}
	dataBytes, err := json.Marshal(data)
	require.NoError(t, err)
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "hibernator-restore-test-plan",
			Namespace: "default",
		},
		Data: map[string]string{"my-target.json": string(dataBytes)},
	}

	cfg := baseConfig("wakeup", "fake")
	cfg.PartialWakeup = true
	fakeExec := &fakeExecutor{typeVal: "fake"}
	r, fc := newTestRunner(cfg, fakeExec, cm)

	_, runErr := r.run(context.Background())
	require.NoError(t, runErr)
	require.True(t, fakeExec.wakeupCalled)

	// Partial wakeup must NOT flip IsLive=false or set restored-<target> so
	// baseline resources remain live and locked to the current cycle.
	var updatedCM corev1.ConfigMap
	require.NoError(t, fc.Get(context.Background(), client.ObjectKey{
		Namespace: "default",
		Name:      "hibernator-restore-test-plan",
	}, &updatedCM))
	_, hasRestored := updatedCM.Annotations[wellknown.AnnotationRestoredPrefix+"my-target"]
	assert.False(t, hasRestored, "partial wakeup must not set restored annotation")

	rd := readRestoreData(t, fc)
	assert.True(t, rd.IsLive, "partial wakeup must preserve IsLive=true")
	assert.Equal(t, "cyc-base", rd.CycleID, "partial wakeup must preserve CycleID")
}
