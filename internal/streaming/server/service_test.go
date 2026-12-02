/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	streamingv1alpha1 "github.com/ardikabs/hibernator/api/streaming/v1alpha1"
	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/streaming/pubsub"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

var (
	clk = clocktesting.NewFakeClock(time.Now())
)

func TestNewExecutionServiceServer(t *testing.T) {
	server := NewExecutionServiceServer(nil, nil, clk)

	require.NotNil(t, server, "expected non-nil server")
	assert.NotNil(t, server.executionStatus, "expected executionStatus to be initialized")
}

func TestReportProgress(t *testing.T) {
	server := NewExecutionServiceServer(nil, nil, clk)

	tests := []struct {
		name   string
		report *streamingv1alpha1.ProgressReport
	}{
		{
			name: "new execution",
			report: &streamingv1alpha1.ProgressReport{
				ExecutionId:     "exec-001",
				Phase:           "Starting",
				ProgressPercent: 10,
				Message:         "Initializing",
			},
		},
		{
			name: "progress update",
			report: &streamingv1alpha1.ProgressReport{
				ExecutionId:     "exec-001",
				Phase:           "Running",
				ProgressPercent: 50,
				Message:         "Processing targets",
			},
		},
		{
			name: "near completion",
			report: &streamingv1alpha1.ProgressReport{
				ExecutionId:     "exec-001",
				Phase:           "Finishing",
				ProgressPercent: 90,
				Message:         "Finalizing",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := server.ReportProgress(context.Background(), tt.report)
			require.NoError(t, err)
			assert.True(t, resp.Acknowledged, "expected acknowledged response")

			// Verify state was stored internally
			server.executionStatusMu.RLock()
			state, exists := server.executionStatus[tt.report.ExecutionId]
			server.executionStatusMu.RUnlock()

			require.True(t, exists, "expected state to be stored")
			assert.Equal(t, tt.report.Phase, state.Phase)
			assert.Equal(t, tt.report.ProgressPercent, state.ProgressPercent)
			assert.Equal(t, tt.report.Message, state.Message)
		})
	}
}

func TestReportCompletion(t *testing.T) {
	server := NewExecutionServiceServer(nil, nil, clk)

	tests := []struct {
		name    string
		report  *streamingv1alpha1.CompletionReport
		wantErr bool
	}{
		{
			name: "successful completion",
			report: &streamingv1alpha1.CompletionReport{
				ExecutionId:  "exec-success",
				Success:      true,
				DurationMs:   5000,
				ErrorMessage: "",
			},
			wantErr: false,
		},
		{
			name: "failed completion",
			report: &streamingv1alpha1.CompletionReport{
				ExecutionId:  "exec-failed",
				Success:      false,
				DurationMs:   3000,
				ErrorMessage: "connection timeout",
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := server.ReportCompletion(context.Background(), tt.report)

			if tt.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.True(t, resp.Acknowledged, "expected acknowledged response")

			// Verify state was cleaned up after completion
			server.executionStatusMu.RLock()
			_, exists := server.executionStatus[tt.report.ExecutionId]
			server.executionStatusMu.RUnlock()

			assert.False(t, exists, "expected state to be cleaned up after completion")
		})
	}
}

func TestHeartbeat(t *testing.T) {
	server := NewExecutionServiceServer(nil, nil, clk)

	// First, create an execution state
	_, _ = server.ReportProgress(context.Background(), &streamingv1alpha1.ProgressReport{
		ExecutionId:     "exec-hb",
		Phase:           "Running",
		ProgressPercent: 25,
	})

	// Record initial heartbeat time
	server.executionStatusMu.RLock()
	initialHeartbeat := server.executionStatus["exec-hb"].LastUpdate
	server.executionStatusMu.RUnlock()

	// Wait a bit and send heartbeat
	clk.Sleep(10 * time.Millisecond)

	req := &streamingv1alpha1.HeartbeatRequest{
		ExecutionId: "exec-hb",
	}

	resp, err := server.Heartbeat(context.Background(), req)
	require.NoError(t, err)
	assert.True(t, resp.Acknowledged, "expected acknowledged response")
	assert.NotEmpty(t, resp.ServerTime, "expected non-empty server time")

	// Verify heartbeat was updated
	server.executionStatusMu.RLock()
	state := server.executionStatus["exec-hb"]
	server.executionStatusMu.RUnlock()

	assert.True(t, state.LastUpdate.After(initialHeartbeat), "expected heartbeat time to be updated")
}

func TestHeartbeat_NonExistentExecution(t *testing.T) {
	server := NewExecutionServiceServer(nil, nil, clk)

	req := &streamingv1alpha1.HeartbeatRequest{
		ExecutionId: "non-existent",
	}

	resp, err := server.Heartbeat(context.Background(), req)
	require.NoError(t, err)
	assert.True(t, resp.Acknowledged, "expected acknowledged response even for non-existent execution")
}

func TestEmitLog(t *testing.T) {
	// Create a fake client with a runner Job
	scheme := runtime.NewScheme()
	require.NoError(t, batchv1.AddToScheme(scheme))
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "hibernate-runner-test-plan-test-target-abcd",
			Namespace: "default",
			Labels: map[string]string{
				wellknown.LabelExecutionID: "test-plan-test-target-1234567890",
				wellknown.LabelPlan:        "test-plan",
				wellknown.LabelTarget:      "test-target",
			},
		},
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(job).
		Build()

	server := NewExecutionServiceServer(fakeClient, nil, clk)

	// Test emitting a log entry
	entry := &streamingv1alpha1.LogEntry{
		ExecutionId: "test-plan-test-target-1234567890",
		Timestamp:   time.Now().Format(time.RFC3339),
		Level:       "INFO",
		Message:     "Test log message",
		Fields: map[string]string{
			"key1": "value1",
		},
	}

	err := server.EmitLog(context.Background(), entry)
	require.NoError(t, err)
}

func TestEmitLog_NilEntry(t *testing.T) {
	server := NewExecutionServiceServer(nil, nil, clk)

	err := server.EmitLog(context.Background(), nil)
	require.Error(t, err, "expected error for nil entry")
}

func TestEmitLog_JobNotFound(t *testing.T) {
	// Create a fake client without any Jobs
	scheme := runtime.NewScheme()
	require.NoError(t, batchv1.AddToScheme(scheme))

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		Build()

	server := NewExecutionServiceServer(fakeClient, nil, clk)

	// Test emitting a log entry when Job doesn't exist
	entry := &streamingv1alpha1.LogEntry{
		ExecutionId: "nonexistent-execution",
		Timestamp:   time.Now().Format(time.RFC3339),
		Level:       "INFO",
		Message:     "Test log message",
	}

	// Should not error - just logs with "unknown" metadata
	err := server.EmitLog(context.Background(), entry)
	require.NoError(t, err, "EmitLog() should not error when Job not found")
}

func TestGetExecutionMetadata(t *testing.T) {
	// Create a fake client with a runner Job
	scheme := runtime.NewScheme()
	require.NoError(t, batchv1.AddToScheme(scheme))

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "hibernate-runner-my-plan-my-target-xyz",
			Namespace: "test-namespace",
			Labels: map[string]string{
				wellknown.LabelExecutionID: "my-plan-my-target-1234567890",
				wellknown.LabelPlan:        "my-plan",
				wellknown.LabelTarget:      "my-target",
			},
		},
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(job).
		Build()

	server := NewExecutionServiceServer(fakeClient, nil, clk)

	meta, err := server.getExecutionMetadata(context.Background(), "my-plan-my-target-1234567890")
	require.NoError(t, err)

	assert.Equal(t, "test-namespace", meta.Namespace)
	assert.Equal(t, "my-plan", meta.PlanName)
	assert.Equal(t, "my-target", meta.TargetName)
	assert.Equal(t, "my-plan-my-target-1234567890", meta.ExecutionID)
}

func TestGetExecutionMetadata_NotFound(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, batchv1.AddToScheme(scheme))

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		Build()

	server := NewExecutionServiceServer(fakeClient, nil, clk)

	_, err := server.getExecutionMetadata(context.Background(), "nonexistent-execution")
	require.Error(t, err, "expected error for non-existent execution")
}

func TestGetExecutionMetadata_MissingPlanLabel(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, batchv1.AddToScheme(scheme))

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "hibernate-runner-broken",
			Namespace: "default",
			Labels: map[string]string{
				wellknown.LabelExecutionID: "broken-execution",
				// Missing LabelPlan
				wellknown.LabelTarget: "my-target",
			},
		},
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(job).
		Build()

	server := NewExecutionServiceServer(fakeClient, nil, clk)

	_, err := server.getExecutionMetadata(context.Background(), "broken-execution")
	require.Error(t, err, "expected error for missing plan label")
}

func TestGetOrCacheExecutionMetadata(t *testing.T) {
	// Create a fake client with a runner Job
	scheme := runtime.NewScheme()
	require.NoError(t, batchv1.AddToScheme(scheme))

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "hibernate-runner-cached",
			Namespace: "test-namespace",
			Labels: map[string]string{
				wellknown.LabelExecutionID: "cached-exec-123",
				wellknown.LabelPlan:        "my-plan",
				wellknown.LabelTarget:      "my-target",
			},
		},
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(job).
		Build()

	server := NewExecutionServiceServer(fakeClient, nil, clk)

	// First call should query K8s API and cache the result
	meta1, err := server.getOrCacheExecutionMetadata(context.Background(), "cached-exec-123")
	require.NoError(t, err)
	assert.Equal(t, "my-plan", meta1.PlanName)

	// Verify metadata is cached
	server.metadataCacheMu.RLock()
	cachedMeta, exists := server.metadataCache["cached-exec-123"]
	server.metadataCacheMu.RUnlock()
	require.True(t, exists, "expected metadata to be cached")
	assert.Equal(t, "my-plan", cachedMeta.PlanName)

	// Second call should return cached result (same pointer)
	meta2, err := server.getOrCacheExecutionMetadata(context.Background(), "cached-exec-123")
	require.NoError(t, err)
	assert.Same(t, meta1, meta2, "expected same cached object")
}

func TestEvictMetadataCache(t *testing.T) {
	server := NewExecutionServiceServer(nil, nil, clk)

	// Manually add metadata to cache
	server.metadataCacheMu.Lock()
	server.metadataCache["exec-to-evict"] = &ExecutionMetadata{
		Namespace:   "test-ns",
		PlanName:    "test-plan",
		TargetName:  "test-target",
		ExecutionID: "exec-to-evict",
	}
	server.metadataCacheMu.Unlock()

	// Verify it's in cache
	server.metadataCacheMu.RLock()
	_, exists := server.metadataCache["exec-to-evict"]
	server.metadataCacheMu.RUnlock()
	require.True(t, exists, "expected metadata to be in cache before eviction")

	// Evict
	server.evictMetadataCache("exec-to-evict")

	// Verify it's gone
	server.metadataCacheMu.RLock()
	_, exists = server.metadataCache["exec-to-evict"]
	server.metadataCacheMu.RUnlock()
	assert.False(t, exists, "expected metadata to be evicted from cache")
}

func TestFetchHibernatePlan(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-plan",
			Namespace: "test-namespace",
		},
	}

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(plan).
		Build()

	server := NewExecutionServiceServer(fakeClient, nil, clk)

	result, err := server.fetchHibernatePlan(context.Background(), "test-namespace", "test-plan")
	require.NoError(t, err)
	require.NotNil(t, result, "expected non-nil plan")
	assert.Equal(t, "test-plan", result.Name)
}

func TestFetchHibernatePlan_NotFound(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		Build()

	server := NewExecutionServiceServer(fakeClient, nil, clk)

	_, err := server.fetchHibernatePlan(context.Background(), "test-namespace", "nonexistent")
	require.Error(t, err, "expected error for non-existent plan")
}

func TestConcurrentAccess(t *testing.T) {
	server := NewExecutionServiceServer(nil, nil, clk)

	done := make(chan bool)

	// Start multiple goroutines accessing the server
	for i := 0; i < 10; i++ {
		go func(id int) {
			execID := "exec-concurrent"
			for j := 0; j < 100; j++ {
				// Progress updates
				_, _ = server.ReportProgress(context.Background(), &streamingv1alpha1.ProgressReport{
					ExecutionId:     execID,
					ProgressPercent: int32((id*100 + j) % 100),
				})

				// Heartbeats
				_, _ = server.Heartbeat(context.Background(), &streamingv1alpha1.HeartbeatRequest{
					ExecutionId: execID,
				})
			}
			done <- true
		}(i)
	}

	// Wait for all goroutines
	for i := 0; i < 10; i++ {
		<-done
	}
}

func TestMultipleExecutions(t *testing.T) {
	server := NewExecutionServiceServer(nil, nil, clk)

	execIDs := []string{"exec-1", "exec-2", "exec-3"}

	// Create progress for each execution
	for i, id := range execIDs {
		_, err := server.ReportProgress(context.Background(), &streamingv1alpha1.ProgressReport{
			ExecutionId:     id,
			Phase:           "Running",
			ProgressPercent: int32((i + 1) * 25),
		})
		require.NoError(t, err)
	}

	// Verify each execution has its own state
	for i, id := range execIDs {
		server.executionStatusMu.RLock()
		state, exists := server.executionStatus[id]
		server.executionStatusMu.RUnlock()

		require.True(t, exists, "expected state for %s", id)
		expectedProgress := int32((i + 1) * 25)
		assert.Equal(t, expectedProgress, state.ProgressPercent, "execution %s progress mismatch", id)
	}
}

func TestCleanupExecution(t *testing.T) {
	server := &ExecutionServiceServer{
		metadataCache:   make(map[string]*ExecutionMetadata),
		executionStatus: make(map[string]*ExecutionState),
		clock:           clk,
	}

	execID := "exec-to-cleanup"

	// Pre-populate both caches
	server.metadataCacheMu.Lock()
	server.metadataCache[execID] = &ExecutionMetadata{
		Namespace:   "test-ns",
		PlanName:    "test-plan",
		TargetName:  "test-target",
		ExecutionID: execID,
	}
	server.metadataCacheMu.Unlock()

	server.executionStatusMu.Lock()
	server.executionStatus[execID] = &ExecutionState{
		ExecutionID:     execID,
		ProgressPercent: 50,
		LastUpdate:      time.Now(),
	}
	server.executionStatusMu.Unlock()

	// Verify both exist
	server.metadataCacheMu.RLock()
	_, metaExists := server.metadataCache[execID]
	server.metadataCacheMu.RUnlock()
	require.True(t, metaExists, "expected metadata in cache before cleanup")

	server.executionStatusMu.RLock()
	_, statusExists := server.executionStatus[execID]
	server.executionStatusMu.RUnlock()
	require.True(t, statusExists, "expected status in cache before cleanup")

	// Cleanup
	server.cleanupExecution(execID)

	// Verify both are removed
	server.metadataCacheMu.RLock()
	_, metaExists = server.metadataCache[execID]
	server.metadataCacheMu.RUnlock()
	assert.False(t, metaExists, "expected metadata to be removed after cleanup")

	server.executionStatusMu.RLock()
	_, statusExists = server.executionStatus[execID]
	server.executionStatusMu.RUnlock()
	assert.False(t, statusExists, "expected status to be removed after cleanup")
}

func TestCleanupStaleExecutions(t *testing.T) {
	server := &ExecutionServiceServer{
		metadataCache:   make(map[string]*ExecutionMetadata),
		executionStatus: make(map[string]*ExecutionState),
		clock:           clock.RealClock{},
	}

	staleDuration := 10 * time.Minute
	now := time.Now()

	// Create a stale execution (older than staleDuration)
	staleExecID := "stale-exec"
	server.metadataCacheMu.Lock()
	server.metadataCache[staleExecID] = &ExecutionMetadata{
		Namespace:   "test-ns",
		PlanName:    "test-plan",
		TargetName:  "stale-target",
		ExecutionID: staleExecID,
	}
	server.metadataCacheMu.Unlock()

	server.executionStatusMu.Lock()
	server.executionStatus[staleExecID] = &ExecutionState{
		ExecutionID:     staleExecID,
		ProgressPercent: 30,
		LastUpdate:      now.Add(-15 * time.Minute), // 15 min ago - stale
	}
	server.executionStatusMu.Unlock()

	// Create a fresh execution (within staleDuration)
	freshExecID := "fresh-exec"
	server.metadataCacheMu.Lock()
	server.metadataCache[freshExecID] = &ExecutionMetadata{
		Namespace:   "test-ns",
		PlanName:    "test-plan",
		TargetName:  "fresh-target",
		ExecutionID: freshExecID,
	}
	server.metadataCacheMu.Unlock()

	server.executionStatusMu.Lock()
	server.executionStatus[freshExecID] = &ExecutionState{
		ExecutionID:     freshExecID,
		ProgressPercent: 50,
		LastUpdate:      now.Add(-5 * time.Minute), // 5 min ago - fresh
	}
	server.executionStatusMu.Unlock()

	// Run cleanup
	server.cleanupStaleExecutions(staleDuration)

	// Verify stale execution is removed
	server.executionStatusMu.RLock()
	_, staleExists := server.executionStatus[staleExecID]
	server.executionStatusMu.RUnlock()
	assert.False(t, staleExists, "expected stale execution to be removed")

	server.metadataCacheMu.RLock()
	_, staleMetaExists := server.metadataCache[staleExecID]
	server.metadataCacheMu.RUnlock()
	assert.False(t, staleMetaExists, "expected stale metadata to be removed")

	// Verify fresh execution is still there
	server.executionStatusMu.RLock()
	_, freshExists := server.executionStatus[freshExecID]
	server.executionStatusMu.RUnlock()
	assert.True(t, freshExists, "expected fresh execution to remain")

	server.metadataCacheMu.RLock()
	_, freshMetaExists := server.metadataCache[freshExecID]
	server.metadataCacheMu.RUnlock()
	assert.True(t, freshMetaExists, "expected fresh metadata to remain")
}

func TestStartCleanupRoutine(t *testing.T) {
	server := &ExecutionServiceServer{
		metadataCache:   make(map[string]*ExecutionMetadata),
		executionStatus: make(map[string]*ExecutionState),
		clock:           clk,
	}

	// Use short durations for testing
	staleDuration := 100 * time.Millisecond

	// Create a stale execution
	staleExecID := "cleanup-routine-stale"
	server.metadataCacheMu.Lock()
	server.metadataCache[staleExecID] = &ExecutionMetadata{
		Namespace:   "test-ns",
		PlanName:    "test-plan",
		TargetName:  "stale-target",
		ExecutionID: staleExecID,
	}
	server.metadataCacheMu.Unlock()

	server.executionStatusMu.Lock()
	server.executionStatus[staleExecID] = &ExecutionState{
		ExecutionID:     staleExecID,
		ProgressPercent: 30,
		LastUpdate:      clk.Now().Add(-200 * time.Millisecond), // Already stale
	}
	server.executionStatusMu.Unlock()

	// Start cleanup routine with cancellable context
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go server.StartCleanupRoutine(ctx, staleDuration)

	// Wait for at least one cleanup cycle (staleDuration/2 = 50ms, wait a bit more)
	// Use require.Eventually to avoid flaky tests
	require.Eventually(t, func() bool {
		server.executionStatusMu.RLock()
		_, exists := server.executionStatus[staleExecID]
		server.executionStatusMu.RUnlock()
		return !exists
	}, 500*time.Millisecond, 10*time.Millisecond, "expected cleanup routine to remove stale execution")

	// Verify metadata is also cleaned up
	server.metadataCacheMu.RLock()
	_, metaExists := server.metadataCache[staleExecID]
	server.metadataCacheMu.RUnlock()
	assert.False(t, metaExists, "expected metadata to be cleaned up")
}

type publishedRecord struct {
	channel string
	event   pubsub.Event
}

type mockPublisher struct {
	mu      sync.Mutex
	events  []publishedRecord
	publish func(ctx context.Context, channel string, event pubsub.Event)
}

func (m *mockPublisher) Publish(ctx context.Context, channel string, event pubsub.Event) {
	if m.publish != nil {
		m.publish(ctx, channel, event)
	}
	m.mu.Lock()
	m.events = append(m.events, publishedRecord{channel: channel, event: event})
	m.mu.Unlock()
}

func (m *mockPublisher) Close() error { return nil }

func (m *mockPublisher) records() []publishedRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]publishedRecord, len(m.events))
	copy(out, m.events)
	return out
}

func newTestSchemeAndObjects(t *testing.T) (*runtime.Scheme, *batchv1.Job) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, batchv1.AddToScheme(scheme))
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "hibernate-runner-test-plan-test-target-abcd",
			Namespace: "default",
			Labels: map[string]string{
				wellknown.LabelExecutionID: "test-plan-test-target-1234567890",
				wellknown.LabelPlan:        "test-plan",
				wellknown.LabelTarget:      "test-target",
			},
		},
	}
	return scheme, job
}

func TestWithPublisher_DefaultsAndNil(t *testing.T) {
	s1 := NewExecutionServiceServer(nil, nil, clk)
	assert.IsType(t, pubsub.NoopPublisher{}, s1.publisher)

	s2 := NewExecutionServiceServer(nil, nil, clk, WithPublisher(nil))
	assert.IsType(t, pubsub.NoopPublisher{}, s2.publisher)

	mockPub := &mockPublisher{}
	s3 := NewExecutionServiceServer(nil, nil, clk, WithPublisher(mockPub))
	assert.Same(t, mockPub, s3.publisher)
}

func TestEmitLog_PublishesEvent(t *testing.T) {
	scheme, job := newTestSchemeAndObjects(t)
	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job).Build()

	mockPub := &mockPublisher{}
	fixedNow := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	testClk := clocktesting.NewFakeClock(fixedNow)

	svc := NewExecutionServiceServer(fakeClient, nil, testClk, WithPublisher(mockPub))

	parsedTS := time.Date(2026, 11, 30, 9, 59, 0, 0, time.UTC)
	require.NoError(t, svc.EmitLog(context.Background(), &streamingv1alpha1.LogEntry{
		ExecutionId: "test-plan-test-target-1234567890",
		Timestamp:   parsedTS.Format(time.RFC3339),
		Level:       "INFO",
		Message:     "stopping rds instance",
		Fields:      map[string]string{"instance": "db-1"},
	}))

	// Unparseable timestamp should fall back to s.clock.Now()
	require.NoError(t, svc.EmitLog(context.Background(), &streamingv1alpha1.LogEntry{
		ExecutionId: "test-plan-test-target-1234567890",
		Timestamp:   "not-a-timestamp",
		Level:       "WARN",
		Message:     "fallback timestamp",
	}))

	recs := mockPub.records()
	require.Len(t, recs, 2)

	expectedCh := pubsub.ChannelForExecution("default", "test-plan", "test-plan-test-target-1234567890")
	assert.Equal(t, expectedCh, recs[0].channel)
	assert.Equal(t, pubsub.Event{
		Type:        pubsub.EventTypeLog,
		Namespace:   "default",
		PlanName:    "test-plan",
		TargetName:  "test-target",
		ExecutionID: "test-plan-test-target-1234567890",
		Timestamp:   parsedTS,
		Level:       "INFO",
		Message:     "stopping rds instance",
		Fields:      map[string]string{"instance": "db-1"},
	}, recs[0].event)

	assert.Equal(t, expectedCh, recs[1].channel)
	assert.Equal(t, fixedNow, recs[1].event.Timestamp)
	assert.Equal(t, "WARN", recs[1].event.Level)
}

func TestEmitLog_SkipsPublishWhenMetadataUnknown(t *testing.T) {
	mockPub := &mockPublisher{}

	// Case 1: nil k8sClient produces "unknown" metadata
	svcNilClient := NewExecutionServiceServer(nil, nil, clk, WithPublisher(mockPub))
	require.NoError(t, svcNilClient.EmitLog(context.Background(), &streamingv1alpha1.LogEntry{
		ExecutionId: "exec-unknown",
		Level:       "INFO",
		Message:     "msg",
	}))

	// Case 2: Job not found in k8sClient
	scheme := runtime.NewScheme()
	require.NoError(t, batchv1.AddToScheme(scheme))
	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	svcMissingJob := NewExecutionServiceServer(fakeClient, nil, clk, WithPublisher(mockPub))
	require.NoError(t, svcMissingJob.EmitLog(context.Background(), &streamingv1alpha1.LogEntry{
		ExecutionId: "exec-missing",
		Level:       "ERROR",
		Message:     "msg",
	}))

	assert.Empty(t, mockPub.records(), "should not publish when metadata is unknown or missing")
}

func TestReportProgress_PublishesEvent(t *testing.T) {
	scheme, job := newTestSchemeAndObjects(t)
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
	}

	fixedNow := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)
	testClk := clocktesting.NewFakeClock(fixedNow)

	t.Run("with plan and recorder", func(t *testing.T) {
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job, plan).Build()
		recorder := events.NewFakeRecorder(10)
		mockPub := &mockPublisher{}
		svc := NewExecutionServiceServer(fakeClient, recorder, testClk, WithPublisher(mockPub))

		resp, err := svc.ReportProgress(context.Background(), &streamingv1alpha1.ProgressReport{
			ExecutionId:     "test-plan-test-target-1234567890",
			Phase:           "Draining",
			ProgressPercent: 65,
			Message:         "draining nodes",
		})
		require.NoError(t, err)
		assert.True(t, resp.Acknowledged)

		recs := mockPub.records()
		require.Len(t, recs, 1)
		assert.Equal(t, pubsub.ChannelForExecution("default", "test-plan", "test-plan-test-target-1234567890"), recs[0].channel)
		assert.Equal(t, pubsub.Event{
			Type:            pubsub.EventTypeProgress,
			Namespace:       "default",
			PlanName:        "test-plan",
			TargetName:      "test-target",
			ExecutionID:     "test-plan-test-target-1234567890",
			Timestamp:       fixedNow,
			Phase:           "Draining",
			ProgressPercent: 65,
			Message:         "draining nodes",
		}, recs[0].event)
	})

	t.Run("still publishes when HibernatePlan fetch fails", func(t *testing.T) {
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job).Build()
		mockPub := &mockPublisher{}
		svc := NewExecutionServiceServer(fakeClient, nil, testClk, WithPublisher(mockPub))

		resp, err := svc.ReportProgress(context.Background(), &streamingv1alpha1.ProgressReport{
			ExecutionId:     "test-plan-test-target-1234567890",
			Phase:           "Running",
			ProgressPercent: 40,
			Message:         "working",
		})
		require.NoError(t, err)
		assert.True(t, resp.Acknowledged)
		require.Len(t, mockPub.records(), 1)
	})

	t.Run("skips publish when job missing or k8sClient nil", func(t *testing.T) {
		mockPub := &mockPublisher{}
		svc := NewExecutionServiceServer(nil, nil, testClk, WithPublisher(mockPub))

		resp, err := svc.ReportProgress(context.Background(), &streamingv1alpha1.ProgressReport{
			ExecutionId:     "exec-no-meta",
			Phase:           "Running",
			ProgressPercent: 10,
		})
		require.NoError(t, err)
		assert.True(t, resp.Acknowledged)
		assert.Empty(t, mockPub.records())
	})
}

func TestReportCompletion_PublishesEventBeforeCleanup(t *testing.T) {
	scheme, job := newTestSchemeAndObjects(t)
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
	}

	fixedNow := time.Date(2026, 11, 30, 10, 10, 0, 0, time.UTC)
	testClk := clocktesting.NewFakeClock(fixedNow)

	tests := []struct {
		name    string
		success bool
		errMsg  string
	}{
		{name: "success completion", success: true},
		{name: "failed completion", success: false, errMsg: "api timeout"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job, plan).Build()
			recorder := events.NewFakeRecorder(10)

			var cachePresentAtPublish bool
			var svc *ExecutionServiceServer
			mockPub := &mockPublisher{
				publish: func(_ context.Context, _ string, _ pubsub.Event) {
					svc.metadataCacheMu.RLock()
					_, cachePresentAtPublish = svc.metadataCache["test-plan-test-target-1234567890"]
					svc.metadataCacheMu.RUnlock()
				},
			}
			svc = NewExecutionServiceServer(fakeClient, recorder, testClk, WithPublisher(mockPub))

			resp, err := svc.ReportCompletion(context.Background(), &streamingv1alpha1.CompletionReport{
				ExecutionId:  "test-plan-test-target-1234567890",
				Success:      tt.success,
				ErrorMessage: tt.errMsg,
			})
			require.NoError(t, err)
			assert.True(t, resp.Acknowledged)
			assert.True(t, cachePresentAtPublish, "completion event must be published before cleanupExecution evicts metadataCache")

			// Verify cleanup ran afterwards
			svc.metadataCacheMu.RLock()
			_, exists := svc.metadataCache["test-plan-test-target-1234567890"]
			svc.metadataCacheMu.RUnlock()
			assert.False(t, exists, "expected metadataCache to be evicted after ReportCompletion")

			recs := mockPub.records()
			require.Len(t, recs, 1)
			assert.Equal(t, pubsub.ChannelForExecution("default", "test-plan", "test-plan-test-target-1234567890"), recs[0].channel)
			require.NotNil(t, recs[0].event.Success)
			assert.Equal(t, tt.success, *recs[0].event.Success)
			assert.Equal(t, tt.errMsg, recs[0].event.Error)
			assert.Equal(t, pubsub.EventTypeCompletion, recs[0].event.Type)
			assert.Equal(t, fixedNow, recs[0].event.Timestamp)
		})
	}

	t.Run("skips publish when metadata unavailable", func(t *testing.T) {
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		mockPub := &mockPublisher{}
		svc := NewExecutionServiceServer(fakeClient, nil, testClk, WithPublisher(mockPub))

		resp, err := svc.ReportCompletion(context.Background(), &streamingv1alpha1.CompletionReport{
			ExecutionId: "missing-exec",
			Success:     true,
		})
		require.NoError(t, err)
		assert.True(t, resp.Acknowledged)
		assert.Empty(t, mockPub.records())
	})
}

func TestPublisher_FullDropNeverBreaksRPCs(t *testing.T) {
	scheme, job := newTestSchemeAndObjects(t)
	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job).Build()

	// Closed ValkeyPublisher (or dropping publisher) must never fail or block RPCs.
	pub := pubsub.NewValkeyPublisherWithClient(nil, logr.Discard())
	require.NoError(t, pub.Close())

	svc := NewExecutionServiceServer(fakeClient, nil, clk, WithPublisher(pub))

	require.NoError(t, svc.EmitLog(context.Background(), &streamingv1alpha1.LogEntry{
		ExecutionId: "test-plan-test-target-1234567890",
		Level:       "INFO",
		Message:     "after publisher closed",
	}))
	pResp, err := svc.ReportProgress(context.Background(), &streamingv1alpha1.ProgressReport{
		ExecutionId:     "test-plan-test-target-1234567890",
		Phase:           "Running",
		ProgressPercent: 50,
	})
	require.NoError(t, err)
	assert.True(t, pResp.Acknowledged)

	cResp, err := svc.ReportCompletion(context.Background(), &streamingv1alpha1.CompletionReport{
		ExecutionId: "test-plan-test-target-1234567890",
		Success:     true,
	})
	require.NoError(t, err)
	assert.True(t, cResp.Acknowledged)
}
