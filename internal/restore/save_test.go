/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package restore

import (
	"context"
	"fmt"
	"testing"

	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestManager_Save(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := NewManager(fakeClient, logr.Discard())

	ctx := context.Background()
	namespace := "test-ns"
	planName := "test-plan"
	targetName := "test-target"

	// Test Save
	data := &Data{
		Target:    targetName,
		Executor:  "eks",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]interface{}{
			"nodeGroups": []interface{}{
				map[string]interface{}{
					"name":    "ng-1",
					"minSize": float64(2),
					"maxSize": float64(5),
				},
			},
		},
	}

	err := mgr.Save(ctx, namespace, planName, targetName, data)
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	var cm corev1.ConfigMap
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: configMapName(planName)}, &cm))
	require.Equal(t, planName, cm.Labels[wellknown.LabelPlan])
	require.Equal(t, wellknown.AppName, cm.Labels[wellknown.LabelPartOf])

	// Test Load
	loaded, err := mgr.Load(ctx, namespace, planName, targetName)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded == nil {
		t.Fatal("Load() returned nil")
	}
	if loaded.Target != targetName {
		t.Errorf("Load() Target = %v, want %v", loaded.Target, targetName)
	}
	if loaded.Executor != "eks" {
		t.Errorf("Load() Executor = %v, want eks", loaded.Executor)
	}

	// Test Load non-existent target
	loaded, err = mgr.Load(ctx, namespace, planName, "non-existent")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded != nil {
		t.Errorf("Load() should return nil for non-existent target")
	}
}

func TestManager_SaveState_NoExisting(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := NewManager(fakeClient, logr.Discard())

	ctx := context.Background()
	namespace := "test-ns"
	planName := "test-plan"
	targetName := "test-target"

	now := metav1.Now()
	// Save new data when no existing data
	data := &Data{
		Target:     targetName,
		Executor:   "rds",
		Version:    1,
		CreatedAt:  now,
		CapturedAt: &now,
		State: map[string]interface{}{
			"i-12345678": map[string]interface{}{
				"instanceId": "i-12345678",
				"wasRunning": false,
			},
			"i-87654321": map[string]interface{}{
				"instanceId": "i-87654321",
				"wasRunning": true,
			},
		},
	}

	err := mgr.SaveState(ctx, namespace, planName, targetName, data, 3, "cycle-1")
	if err != nil {
		t.Fatalf("SaveState() error = %v", err)
	}

	// Verify data was saved
	loaded, err := mgr.Load(ctx, namespace, planName, targetName)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	require.NoError(t, err)
	require.NotEmpty(t, loaded)

	// Verify instance data is preserved
	require.Equal(t, "i-12345678", loaded.State["i-12345678"].(map[string]any)["instanceId"])
	require.Equal(t, "i-87654321", loaded.State["i-87654321"].(map[string]any)["instanceId"])

	// Verify CycleID is set at the data level for this target
	require.Equal(t, "cycle-1", loaded.CycleID, "CycleID should be set at data level")
	// Verify Status entries exist for both resources
	require.NotNil(t, loaded.Status, "Status map should be initialized")
	require.Contains(t, loaded.Status, "i-12345678", "Resource should have status entry")
	require.Contains(t, loaded.Status, "i-87654321", "Resource should have status entry")
}

// TestManager_SaveState_FirstSave_WithoutTrackingFields verifies that on first save
// (when no existing data), staleCounts and managedByCycleIDs are properly initialized
// even when not explicitly provided in the input data.
func TestManager_SaveState_FirstSave_WithoutTrackingFields(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := NewManager(fakeClient, logr.Discard())

	ctx := context.Background()
	namespace := "test-ns"
	planName := "test-plan"
	targetName := "test-target"

	now := metav1.Now()
	// First save with data that doesn't have staleCounts and managedByCycleIDs
	// This simulates what accumulator.go does
	data := &Data{
		Target:     targetName,
		Executor:   "rds",
		Version:    1,
		CreatedAt:  now,
		CapturedAt: &now,
		IsLive:     true,
		State: map[string]interface{}{
			"i-123": map[string]interface{}{
				"instanceId": "i-123",
				"wasRunning": true,
			},
			"i-456": map[string]interface{}{
				"instanceId": "i-456",
				"wasRunning": false, // Not in demanded state
			},
		},
		// Note: StaleCounts and ManagedByCycleIDs are nil (not set)
	}

	err := mgr.SaveState(ctx, namespace, planName, targetName, data, 3, "cycle-1")
	require.NoError(t, err)

	// Load and verify
	loaded, err := mgr.Load(ctx, namespace, planName, targetName)
	require.NoError(t, err)
	require.NotNil(t, loaded)

	// Verify Status map is initialized with entries for all resources
	require.NotNil(t, loaded.Status, "Status map should be initialized")
	require.Contains(t, loaded.Status, "i-123", "Resource should have status entry")
	require.Contains(t, loaded.Status, "i-456", "Resource should have status entry")
	// Both should have StaleCount=0 since they were just reported
	require.Equal(t, 0, loaded.Status["i-123"].StaleCount, "Fresh resource should have StaleCount=0")
	require.Equal(t, 0, loaded.Status["i-456"].StaleCount, "Fresh resource should have StaleCount=0")
	// Verify CycleID is set at data level
	require.Equal(t, "cycle-1", loaded.CycleID, "CycleID should be set at data level")
}

// TestManager_SaveState_BackwardCompatibility_NoTrackingFields verifies backward compatibility
// with existing restore data that doesn't have staleCounts and managedByCycleIDs fields.
func TestManager_SaveState_BackwardCompatibility_NoTrackingFields(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := NewManager(fakeClient, logr.Discard())

	ctx := context.Background()
	namespace := "test-ns"
	planName := "test-plan"
	targetName := "test-target"

	// Simulate old-format data without tracking fields by using raw JSON
	oldFormatJSON := `{
		"target": "test-target",
		"executor": "rds",
		"version": 1,
		"isLive": true,
		"createdAt": "2024-01-01T00:00:00Z",
		"state": {
			"i-123": {"instanceId": "i-123", "wasRunning": true}
		}
	}`

	// Create ConfigMap with old-format data
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      configMapName(planName),
			Namespace: namespace,
			Labels: map[string]string{
				wellknown.LabelPlan: planName,
			},
		},
		Data: map[string]string{
			fmt.Sprintf("%s.json", targetName): oldFormatJSON,
		},
	}
	err := fakeClient.Create(ctx, cm)
	require.NoError(t, err)

	// Now do a new save - this should handle missing fields gracefully
	now := metav1.Now()
	newData := &Data{
		Target:     targetName,
		Executor:   "rds",
		Version:    2,
		CreatedAt:  now,
		CapturedAt: &now,
		IsLive:     true,
		State: map[string]interface{}{
			"i-123": map[string]interface{}{
				"instanceId": "i-123",
				"wasRunning": true,
			},
			"i-new": map[string]interface{}{
				"instanceId": "i-new",
				"wasRunning": true,
			},
		},
	}

	err = mgr.SaveState(ctx, namespace, planName, targetName, newData, 3, "cycle-2")
	require.NoError(t, err)

	// Load and verify backward compatibility
	loaded, err := mgr.Load(ctx, namespace, planName, targetName)
	require.NoError(t, err)
	require.NotNil(t, loaded)

	// Verify both old and new resources are present
	require.NotNil(t, loaded.State["i-123"], "Old resource should be preserved")
	require.NotNil(t, loaded.State["i-new"], "New resource should be added")

	// Verify tracking fields are now properly initialized
	require.NotEmpty(t, loaded.CycleID, "ManagedByCycleIDs should be initialized after merge")
	require.Equal(t, "cycle-2", loaded.CycleID)
	require.Equal(t, "cycle-2", loaded.CycleID)
}

// TestManager_SaveState_StalenessHousekeeping comprehensively tests staleness tracking and eviction:
// 1. Resources accumulate stale counts when not reported
// 2. Stale counts are cleared when resources are reported again
// 3. Resources are evicted after maxStaleCount consecutive misses
// 4. ManagedByCycleIDs is properly cleaned up on eviction
// 5. State is preserved until eviction threshold is reached
func TestManager_SaveState_StalenessHousekeeping(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := NewManager(fakeClient, logr.Discard())

	ctx := context.Background()
	namespace := "test-ns"
	planName := "test-plan"
	targetName := "test-target"
	maxStaleCount := 3

	t.Run("staleness_accumulation_and_eviction", func(t *testing.T) {
		// === CYCLE 1: Initial state with 3 resources ===
		cycle1Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-active": map[string]any{"desired": 2, "wasScaled": true},
				"ng-stale":  map[string]any{"desired": 3, "wasScaled": true},
				"ng-evict":  map[string]any{"desired": 1, "wasScaled": true},
			},
		}

		err := mgr.SaveState(ctx, namespace, planName, targetName, cycle1Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		loaded, _ := mgr.Load(ctx, namespace, planName, targetName)
		require.Len(t, loaded.State, 3)
		require.NotEmpty(t, loaded.CycleID)
		require.Len(t, loaded.Status, 3, "All resources should have status entries")
		// All should have StaleCount=0 since they were just reported
		for _, key := range []string{"ng-active", "ng-stale", "ng-evict"} {
			require.Equal(t, 0, loaded.Status[key].StaleCount, "Fresh resource should have StaleCount=0")
		}

		// === CYCLE 2: ng-stale and ng-evict not reported ===
		cycle2Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-active": map[string]any{"desired": 2, "wasScaled": true},
				// ng-stale and ng-evict missing
			},
		}

		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle2Data, maxStaleCount, "cycle-002")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
		// Stale counts incremented for missing resources
		require.Equal(t, 1, loaded.Status["ng-stale"].StaleCount)
		require.Equal(t, 1, loaded.Status["ng-evict"].StaleCount)
		// State preserved for stale resources
		require.NotNil(t, loaded.State["ng-stale"])
		require.NotNil(t, loaded.State["ng-evict"])
		// Active resource updated with new cycle
		require.Equal(t, "cycle-002", loaded.CycleID)
		// Note: CycleID is now at data level, not per-resource
		// Stale resources maintain their state but accumulate StaleCount

		// === CYCLE 3: ng-stale still missing, ng-evict still missing ===
		cycle3Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-active": map[string]any{"desired": 2, "wasScaled": true},
			},
		}

		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle3Data, maxStaleCount, "cycle-003")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
		// Stale counts now at 2
		require.Equal(t, 2, loaded.Status["ng-stale"].StaleCount)
		require.Equal(t, 2, loaded.Status["ng-evict"].StaleCount)
		// State still preserved
		require.NotNil(t, loaded.State["ng-stale"])
		require.NotNil(t, loaded.State["ng-evict"])

		// === CYCLE 4: ng-stale reported again (recovers), ng-evict still missing ===
		cycle4Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-active": map[string]any{"desired": 2, "wasScaled": true},
				"ng-stale":  map[string]any{"desired": 3, "wasScaled": true}, // Back!
			},
		}

		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle4Data, maxStaleCount, "cycle-004")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
		// ng-stale stale count cleared
		require.Empty(t, loaded.Status["ng-stale"].StaleCount)
		require.Equal(t, "cycle-004", loaded.CycleID)
		// ng-evict reached threshold (3) and was EVICTED in this cycle
		require.Nil(t, loaded.State["ng-evict"])
		// Evicted resources don't have status entries
		require.NotContains(t, loaded.Status, "ng-evict", "Evicted resource should not have status entry")
		// Only 2 resources remaining (ng-active, ng-stale)
		require.Len(t, loaded.State, 2)
		require.NotEmpty(t, loaded.CycleID)
	})

	// Reset for next test
	_ = mgr.UnlockRestoreData(ctx, namespace, planName)

	t.Run("stale_resources_preserve_state_until_eviction", func(t *testing.T) {
		// Create resources with detailed state
		cycle1Data := &Data{
			Target:    targetName,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-123": map[string]any{
					"instanceId":   "i-123",
					"wasRunning":   true,
					"instanceType": "t3.micro",
					"tags": map[string]string{
						"Name":        "test-instance",
						"Environment": "prod",
					},
				},
			},
		}

		err := mgr.SaveState(ctx, namespace, planName, targetName, cycle1Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		// Cycles 2-3: Resource not reported but state preserved
		for i := 2; i <= 3; i++ {
			cycleData := &Data{
				Target:    targetName,
				Executor:  "ec2",
				Version:   1,
				CreatedAt: metav1.Now(),
				State:     map[string]any{}, // Empty
			}
			err = mgr.SaveState(ctx, namespace, planName, targetName, cycleData, maxStaleCount, fmt.Sprintf("cycle-00%d", i))
			require.NoError(t, err)
		}

		loaded, _ := mgr.Load(ctx, namespace, planName, targetName)
		// State should still have original values before eviction
		require.Equal(t, 2, loaded.Status["i-123"].StaleCount)
		state := loaded.State["i-123"].(map[string]any)
		require.Equal(t, "i-123", state["instanceId"])
		require.Equal(t, "t3.micro", state["instanceType"])
		// JSON unmarshals nested maps as map[string]interface{}
		tags := state["tags"].(map[string]any)
		require.Equal(t, "test-instance", tags["Name"])

		// Cycle 4: Resource evicted
		cycle4Data := &Data{
			Target:    targetName,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State:     map[string]any{}, // Empty
		}
		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle4Data, maxStaleCount, "cycle-004")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
		// Now fully removed
		require.Nil(t, loaded.State["i-123"])
		require.Empty(t, loaded.Status["i-123"].StaleCount)
	})

	_ = mgr.UnlockRestoreData(ctx, namespace, planName)

	t.Run("multiple_resources_partial_reporting", func(t *testing.T) {
		// Initial: 5 resources
		cycle1Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-1": map[string]any{"desired": 1, "wasScaled": true},
				"ng-2": map[string]any{"desired": 2, "wasScaled": true},
				"ng-3": map[string]any{"desired": 3, "wasScaled": true},
				"ng-4": map[string]any{"desired": 4, "wasScaled": true},
				"ng-5": map[string]any{"desired": 5, "wasScaled": true},
			},
		}

		err := mgr.SaveState(ctx, namespace, planName, targetName, cycle1Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		// Cycle 2: Report only ng-1, ng-3, ng-5
		cycle2Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-1": map[string]any{"desired": 1, "wasScaled": true},
				"ng-3": map[string]any{"desired": 3, "wasScaled": true},
				"ng-5": map[string]any{"desired": 5, "wasScaled": true},
			},
		}

		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle2Data, maxStaleCount, "cycle-002")
		require.NoError(t, err)

		loaded, _ := mgr.Load(ctx, namespace, planName, targetName)
		// ng-2 and ng-4 should have staleCount=1
		require.Equal(t, 1, loaded.Status["ng-2"].StaleCount)
		require.Equal(t, 1, loaded.Status["ng-4"].StaleCount)
		// ng-1, ng-3, ng-5 should have no stale count and updated cycle
		require.Empty(t, loaded.Status["ng-1"].StaleCount)
		require.Empty(t, loaded.Status["ng-3"].StaleCount)
		require.Empty(t, loaded.Status["ng-5"].StaleCount)
		require.Equal(t, "cycle-002", loaded.CycleID)
		require.Equal(t, "cycle-002", loaded.CycleID)
		require.Equal(t, "cycle-002", loaded.CycleID)
		// All 5 still in state
		require.Len(t, loaded.State, 5)
	})

	_ = mgr.UnlockRestoreData(ctx, namespace, planName)
	uniqueTarget3 := "demanded-state-target"

	t.Run("reported_but_not_in_demanded_state_drops_tracker", func(t *testing.T) {
		// This is DIFFERENT from staleness - resource IS reported but NOT in demanded state
		// Cycle 1: Resource in demanded state
		cycle1Data := &Data{
			Target:    uniqueTarget3,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-123456": map[string]any{"instanceId": "i-123456", "wasRunning": true, "type": "t3.micro"},
			},
		}

		err := mgr.SaveState(ctx, namespace, planName, uniqueTarget3, cycle1Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		loaded, _ := mgr.Load(ctx, namespace, planName, uniqueTarget3)
		require.Equal(t, "cycle-001", loaded.CycleID)
		require.Equal(t, "t3.micro", loaded.State["i-123456"].(map[string]any)["type"])

		// Cycle 2: SAME resource reported but NOT in demanded state (wasRunning=false)
		// This is KEY: resource IS in the reported state, just not in demanded state
		cycle2Data := &Data{
			Target:    uniqueTarget3,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				// Resource IS reported but wasRunning=false (not in demanded state)
				"i-123456": map[string]any{"instanceId": "i-123456", "wasRunning": false, "type": "t3.small"},
			},
		}

		// Same cycle ID restart (user restarted operation with same cycle ID)
		err = mgr.SaveState(ctx, namespace, planName, uniqueTarget3, cycle2Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, uniqueTarget3)

		// CRITICAL: Same cycle ID restart - resource PRESERVES marker even if non-demanded
		// This is intentional: user responsibility for post-hibernation state
		require.Equal(t, "cycle-001", loaded.CycleID,
			"Same cycle ID restart: previously marked resource should preserve marker (user responsibility)")

		// State should be PRESERVED for same-cycle-id restart (user responsibility)
		require.Equal(t, true, loaded.State["i-123456"].(map[string]any)["wasRunning"],
			"wasRunning should be preserved for same-cycle-id restart")
		require.Equal(t, "t3.micro", loaded.State["i-123456"].(map[string]any)["type"],
			"type should be preserved for same-cycle-id restart")

		// Stale count should NOT be incremented (resource WAS reported)
		require.Empty(t, loaded.Status["i-123456"].StaleCount,
			"Stale count should not increment when resource is reported")

		// Cycle 3: Resource comes back to demanded state
		cycle3Data := &Data{
			Target:    uniqueTarget3,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-123456": map[string]any{"instanceId": "i-123456", "wasRunning": true, "type": "t3.large"},
			},
		}

		err = mgr.SaveState(ctx, namespace, planName, uniqueTarget3, cycle3Data, maxStaleCount, "cycle-003")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, uniqueTarget3)

		// Resource should be UPDATE tracker with NEW cycle ID (back to demanded state)
		require.Equal(t, "cycle-003", loaded.CycleID,
			"Resource back in demanded state should update tracker with current cycle ID")
		require.Equal(t, "t3.large", loaded.State["i-123456"].(map[string]any)["type"],
			"type should reflect latest capture")
	})
}

// TestManager_SaveState_IdempotencyAndStaleness comprehensively tests:
// 1. Idempotency during restart (retry hibernation with same resources)
// 2. Staleness tracking (resources not reported in a cycle)
// 3. Staleness housekeeping (eviction after maxStaleCount)
func TestManager_SaveState_IdempotencyAndStaleness(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := NewManager(fakeClient, logr.Discard())

	ctx := context.Background()
	namespace := "test-ns"
	planName := "test-plan"
	targetName := "ec2-target"
	maxStaleCount := 3

	// === Attempt 1: Initial hibernation ===
	// 3 instances reported: but i-33333333 is already stopped (wasRunning=false) - should NOT be in demanded state
	cycle1Data := &Data{
		Target:    targetName,
		Executor:  "ec2",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-11111111": map[string]any{"instanceId": "i-11111111", "wasRunning": true, "instanceType": "t3.micro"},
			"i-22222222": map[string]any{"instanceId": "i-22222222", "wasRunning": true, "instanceType": "t3.small"},
			"i-33333333": map[string]any{"instanceId": "i-33333333", "wasRunning": false, "instanceType": "t3.medium"},
		},
	}

	err := mgr.SaveState(ctx, namespace, planName, targetName, cycle1Data, maxStaleCount, "cycle-001")
	require.NoError(t, err)

	loaded, _ := mgr.Load(ctx, namespace, planName, targetName)
	require.Len(t, loaded.State, 3)
	// CycleID is set at data level for all resources in this target
	require.Equal(t, "cycle-001", loaded.CycleID)
	// All resources should have status entries with StaleCount=0
	require.Len(t, loaded.Status, 3, "All resources should have status entries")
	for _, key := range []string{"i-11111111", "i-22222222", "i-33333333"} {
		require.Equal(t, 0, loaded.Status[key].StaleCount, "Fresh resource should have StaleCount=0")
	}

	// Verify instanceType is preserved
	require.Equal(t, "t3.micro", loaded.State["i-11111111"].(map[string]any)["instanceType"])

	// === Attempt 2: Retry hibernation (simulates restart due to failure) ===
	// 3 instances again reproted: but i-33333333 is already started so that it can be recorded in hibernation state
	// but the others already in stopped state from last hibernation operation - should still be in demanded state
	cycle2Data := &Data{
		Target:    targetName,
		Executor:  "ec2",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			// Because these resources reported from API, it shown with was running false, cause it already stopped from last hibernation operation.
			"i-11111111": map[string]any{"instanceId": "i-11111111", "wasRunning": false, "instanceType": "t3.micro"},
			"i-22222222": map[string]any{"instanceId": "i-22222222", "wasRunning": false, "instanceType": "t3.small"},

			// However, i-33333333 is reported with different result, it was running
			"i-33333333": map[string]any{"instanceId": "i-33333333", "wasRunning": true, "instanceType": "t3.medium"},
		},
	}

	// Same cycle ID restart (user restarted operation with same cycle ID)
	err = mgr.SaveState(ctx, namespace, planName, targetName, cycle2Data, maxStaleCount, "cycle-001")
	require.NoError(t, err)

	loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
	// i-11111111 and i-22222222 should have same cycleID
	require.Equal(t, "cycle-001", loaded.CycleID)
	require.True(t, loaded.State["i-11111111"].(map[string]any)["wasRunning"].(bool) == true)
	require.Equal(t, "cycle-001", loaded.CycleID)
	require.True(t, loaded.State["i-22222222"].(map[string]any)["wasRunning"].(bool) == true)
	// i-33333333 should PRESERVE marker (same cycle ID restart - user responsibility)
	require.NotEmpty(t, loaded.CycleID, "Same cycle ID restart: previously marked resource should preserve marker")
	// But wasRunning should be updated to false from current capture
	require.True(t, loaded.State["i-33333333"].(map[string]any)["wasRunning"].(bool) != false)
	// All resources should have status entries with StaleCount=0
	require.Len(t, loaded.Status, 3, "All resources should have status entries")
	for _, key := range []string{"i-11111111", "i-22222222", "i-33333333"} {
		require.Equal(t, 0, loaded.Status[key].StaleCount, "Reported resource should have StaleCount=0")
	}

	// === Attempt 3: Instance 3 not reported at all (missing from API) ===
	// This tests staleness tracking
	cycle3Data := &Data{
		Target:    targetName,
		Executor:  "ec2",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-11111111": map[string]any{"instanceId": "i-11111111", "wasRunning": true, "instanceType": "t3.micro"},
			"i-22222222": map[string]any{"instanceId": "i-22222222", "wasRunning": true, "instanceType": "t3.small"},
		},
	}

	err = mgr.SaveState(ctx, namespace, planName, targetName, cycle3Data, maxStaleCount, "cycle-002")
	require.NoError(t, err)

	loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
	require.Equal(t, "cycle-002", loaded.CycleID)
	require.True(t, loaded.State["i-11111111"].(map[string]any)["wasRunning"].(bool) == true)
	require.Equal(t, "cycle-002", loaded.CycleID)
	require.True(t, loaded.State["i-22222222"].(map[string]any)["wasRunning"].(bool) == true)
	// i-33333333 should still exist but have staleCount incremented
	require.Equal(t, 1, loaded.Status["i-33333333"].StaleCount)
	// i-33333333 should still be in state (not evicted yet)
	require.NotNil(t, loaded.State["i-33333333"])

	// === Attempt 4: Instance 3 still not reported ===
	cycle4Data := &Data{
		Target:    targetName,
		Executor:  "ec2",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-11111111": map[string]any{"instanceId": "i-11111111", "wasRunning": true, "instanceType": "t3.micro"},
			"i-22222222": map[string]any{"instanceId": "i-22222222", "wasRunning": true, "instanceType": "t3.small"},
		},
	}

	err = mgr.SaveState(ctx, namespace, planName, targetName, cycle4Data, maxStaleCount, "cycle-003")
	require.NoError(t, err)

	loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
	// i-33333333 staleCount now 2
	require.Equal(t, 2, loaded.Status["i-33333333"].StaleCount)

	// === Attempt 5: Instance 3 reported again (recovered) ===
	cycle5Data := &Data{
		Target:    targetName,
		Executor:  "ec2",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-11111111": map[string]any{"instanceId": "i-11111111", "wasRunning": true, "instanceType": "t3.micro"},
			"i-22222222": map[string]any{"instanceId": "i-22222222", "wasRunning": true, "instanceType": "t3.small"},
			"i-33333333": map[string]any{"instanceId": "i-33333333", "wasRunning": true, "instanceType": "t3.medium"}, // Back online!
		},
	}

	err = mgr.SaveState(ctx, namespace, planName, targetName, cycle5Data, maxStaleCount, "cycle-004")
	require.NoError(t, err)

	loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
	// i-33333333 staleCount should be cleared
	require.Empty(t, loaded.Status["i-33333333"].StaleCount)
	// i-33333333 should have new cycleID (back in demanded state)
	require.Equal(t, "cycle-004", loaded.CycleID)

	// === Attempt 6-7: Instance 2 disappears completely (will be evicted) ===
	cycle6Data := &Data{
		Target:    targetName,
		Executor:  "ec2",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-11111111": map[string]any{"instanceId": "i-11111111", "wasRunning": true, "instanceType": "t3.micro"},
			"i-33333333": map[string]any{"instanceId": "i-33333333", "wasRunning": true, "instanceType": "t3.medium"},
			// i-22222222 missing
		},
	}

	err = mgr.SaveState(ctx, namespace, planName, targetName, cycle6Data, maxStaleCount, "cycle-005")
	require.NoError(t, err)

	cycle7Data := &Data{
		Target:    targetName,
		Executor:  "ec2",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-11111111": map[string]any{"instanceId": "i-11111111", "wasRunning": true, "instanceType": "t3.micro"},
			"i-33333333": map[string]any{"instanceId": "i-33333333", "wasRunning": true, "instanceType": "t3.medium"},
		},
	}

	err = mgr.SaveState(ctx, namespace, planName, targetName, cycle7Data, maxStaleCount, "cycle-006")
	require.NoError(t, err)

	loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
	// i-22222222 should have staleCount=2
	require.Equal(t, 2, loaded.Status["i-22222222"].StaleCount)

	// === Attempt 8: Final cycle - i-22222222 exceeds maxStaleCount and is evicted ===
	cycle8Data := &Data{
		Target:    targetName,
		Executor:  "ec2",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-11111111": map[string]any{"instanceId": "i-11111111", "wasRunning": true, "instanceType": "t3.micro"},
			"i-33333333": map[string]any{"instanceId": "i-33333333", "wasRunning": true, "instanceType": "t3.medium"},
		},
	}

	err = mgr.SaveState(ctx, namespace, planName, targetName, cycle8Data, maxStaleCount, "cycle-007")
	require.NoError(t, err)

	loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
	// i-22222222 should be EVICTED (staleCount reached 3)
	require.Nil(t, loaded.State["i-22222222"])
	require.Empty(t, loaded.Status["i-22222222"].StaleCount)
	// Only 2 instances remaining
	require.Len(t, loaded.State, 2)

	// === FINAL VERIFICATION: Restart hibernation after eviction ===
	// Simulate a retry after eviction - new instance should be captured fresh
	cycle9Data := &Data{
		Target:    targetName,
		Executor:  "ec2",
		Version:   1,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-11111111": map[string]any{"instanceId": "i-11111111", "wasRunning": true, "instanceType": "t3.micro"},
			"i-33333333": map[string]any{"instanceId": "i-33333333", "wasRunning": true, "instanceType": "t3.medium"},
			"i-22222222": map[string]any{"instanceId": "i-22222222", "wasRunning": true, "instanceType": "t3.small"}, // New instance with same ID
		},
	}

	err = mgr.SaveState(ctx, namespace, planName, targetName, cycle9Data, maxStaleCount, "cycle-008")
	require.NoError(t, err)

	loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
	// i-22222222 should be captured as NEW with fresh cycleID
	require.Equal(t, "cycle-008", loaded.CycleID)
	require.Len(t, loaded.State, 3)
}

// TestManager_SaveState_ManagedByCycleIDEdgeCases tests edge cases for ManagedByCycleIDs tracking:
// 1. Resource toggles between demanded and non-demanded state multiple times
// 2. All resources drop out of demanded state (empty tracker)
// 3. Resource re-enters demanded state after being dropped
// 4. Mix of wasRunning and wasScaled executors
// 5. Cycle ID reset behavior verification
func TestManager_SaveState_ManagedByCycleIDEdgeCases(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := NewManager(fakeClient, logr.Discard())

	ctx := context.Background()
	namespace := "test-ns"
	planName := "test-plan"
	targetName := "eks-target"
	maxStaleCount := 3

	// === EDGE CASE 1: Resource toggles between demanded/non-demanded state ===
	t.Run("resource_toggle_demanded_state", func(t *testing.T) {
		// Cycle 1: In demanded state
		cycle1Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-1": map[string]any{"desired": 2, "wasScaled": true},
			},
		}
		err := mgr.SaveState(ctx, namespace, planName, targetName, cycle1Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		loaded, _ := mgr.Load(ctx, namespace, planName, targetName)
		require.Equal(t, "cycle-001", loaded.CycleID)

		// Cycle 2: NOT in demanded state (wasScaled=false)
		cycle2Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-1": map[string]any{"desired": 0, "wasScaled": false},
			},
		}
		// Same cycle ID restart (user restarted operation with same cycle ID)
		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle2Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
		// Same cycle ID restart - preserves marker (user responsibility)
		require.Equal(t, "cycle-001", loaded.CycleID,
			"Same cycle ID restart: previously marked resource should preserve marker (user responsibility)")

		// Cycle 3: Back in demanded state
		cycle3Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-1": map[string]any{"desired": 3, "wasScaled": true},
			},
		}
		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle3Data, maxStaleCount, "cycle-003")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
		// Should UPDATE tracker with new cycle ID (back to demanded state)
		require.Equal(t, "cycle-003", loaded.CycleID)
	})

	// Reset for next test
	_ = mgr.UnlockRestoreData(ctx, namespace, planName)

	// === EDGE CASE 2: All resources drop out of demanded state ===
	t.Run("all_resources_not_demanded", func(t *testing.T) {
		// Cycle 1: Multiple resources in demanded state
		cycle1Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-1": map[string]any{"desired": 2, "wasScaled": true},
				"ng-2": map[string]any{"desired": 3, "wasScaled": true},
				"ng-3": map[string]any{"desired": 1, "wasScaled": true},
			},
		}
		err := mgr.SaveState(ctx, namespace, planName, targetName, cycle1Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		loaded, _ := mgr.Load(ctx, namespace, planName, targetName)
		require.NotEmpty(t, loaded.CycleID)

		// Cycle 2: NONE in demanded state
		cycle2Data := &Data{
			Target:    targetName,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"ng-1": map[string]any{"desired": 0, "wasScaled": false},
				"ng-2": map[string]any{"desired": 0, "wasScaled": false},
				"ng-3": map[string]any{"desired": 0, "wasScaled": false},
			},
		}
		// Same cycle ID restart (user restarted operation with same cycle ID)
		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle2Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
		// Same cycle ID restart - preserves all markers (user responsibility)
		require.NotEmpty(t, loaded.CycleID)
		require.Equal(t, "cycle-001", loaded.CycleID)
		require.Equal(t, "cycle-001", loaded.CycleID)
		require.Equal(t, "cycle-001", loaded.CycleID)
		// State should still have all resources
		require.Len(t, loaded.State, 3)
	})

	// Reset for next test - use unique target to avoid state leakage
	_ = mgr.UnlockRestoreData(ctx, namespace, planName)
	uniqueTarget := "mixed-types-target"

	// === EDGE CASE 3: Mix of wasRunning (EC2) and wasScaled (EKS) executors ===
	t.Run("mixed_executor_types", func(t *testing.T) {
		// EC2-style: wasRunning
		ec2Data := &Data{
			Target:    uniqueTarget,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-123": map[string]any{"instanceId": "i-123", "wasRunning": true},
				"i-456": map[string]any{"instanceId": "i-456", "wasRunning": false}, // not demanded
			},
		}
		err := mgr.SaveState(ctx, namespace, planName, uniqueTarget, ec2Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		loaded, _ := mgr.Load(ctx, namespace, planName, uniqueTarget)
		require.Equal(t, "cycle-001", loaded.CycleID)
		// Verify status entries exist for both resources
		require.Len(t, loaded.Status, 2, "All resources should have status entries")
		require.Contains(t, loaded.Status, "i-123")
		require.Contains(t, loaded.Status, "i-456")

		// EKS-style: wasScaled - same target, should preserve i-123, add i-456 if demanded
		eksData := &Data{
			Target:    uniqueTarget,
			Executor:  "eks",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-123": map[string]any{"instanceId": "i-123", "wasRunning": true},
				"i-456": map[string]any{"instanceId": "i-456", "wasRunning": true}, // now demanded
			},
		}
		err = mgr.SaveState(ctx, namespace, planName, uniqueTarget, eksData, maxStaleCount, "cycle-002")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, uniqueTarget)
		require.Equal(t, "cycle-002", loaded.CycleID,
			"Previously tracked resource in demanded state should update cycle ID")
		require.Equal(t, "cycle-002", loaded.CycleID,
			"Newly demanded resource should get current cycle ID")
	})

	// Reset for next test - use unique target to avoid state leakage
	_ = mgr.UnlockRestoreData(ctx, namespace, planName)
	newResourcesTarget := "new-resources-target"

	// === EDGE CASE 4: New resources added in subsequent cycles ===
	t.Run("new_resources_added_later", func(t *testing.T) {
		// Cycle 1: 2 resources
		cycle1Data := &Data{
			Target:    newResourcesTarget,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-111": map[string]any{"instanceId": "i-111", "wasRunning": true},
				"i-222": map[string]any{"instanceId": "i-222", "wasRunning": true},
			},
		}
		err := mgr.SaveState(ctx, namespace, planName, newResourcesTarget, cycle1Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		loaded, _ := mgr.Load(ctx, namespace, planName, newResourcesTarget)
		require.NotEmpty(t, loaded.CycleID)

		// Cycle 2: New resource added
		cycle2Data := &Data{
			Target:    newResourcesTarget,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-111": map[string]any{"instanceId": "i-111", "wasRunning": true},
				"i-222": map[string]any{"instanceId": "i-222", "wasRunning": true},
				"i-333": map[string]any{"instanceId": "i-333", "wasRunning": true}, // NEW
			},
		}
		err = mgr.SaveState(ctx, namespace, planName, newResourcesTarget, cycle2Data, maxStaleCount, "cycle-002")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, newResourcesTarget)
		// All should have cycle-002 (existing updated, new added with current cycle)
		require.Equal(t, "cycle-002", loaded.CycleID)
		require.Equal(t, "cycle-002", loaded.CycleID)
		require.Equal(t, "cycle-002", loaded.CycleID)
	})

	// Reset for next test
	_ = mgr.UnlockRestoreData(ctx, namespace, planName)

	// === EDGE CASE 5: Verify cycle ID is always current cycle, never preserved ===
	t.Run("cycle_id_never_preserved", func(t *testing.T) {
		// Cycle 1
		cycle1Data := &Data{
			Target:    targetName,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-stable": map[string]any{"instanceId": "i-stable", "wasRunning": true},
			},
		}
		err := mgr.SaveState(ctx, namespace, planName, targetName, cycle1Data, maxStaleCount, "old-cycle")
		require.NoError(t, err)

		loaded, _ := mgr.Load(ctx, namespace, planName, targetName)
		require.Equal(t, "old-cycle", loaded.CycleID)

		// Cycle 2: Different cycle ID
		cycle2Data := &Data{
			Target:    targetName,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-stable": map[string]any{"instanceId": "i-stable", "wasRunning": true},
			},
		}
		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle2Data, maxStaleCount, "new-cycle")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
		// Should be UPDATED to new cycle, not preserved as old-cycle
		require.Equal(t, "new-cycle", loaded.CycleID)
		require.NotEqual(t, "old-cycle", loaded.CycleID)
	})

	// Reset for next test
	_ = mgr.UnlockRestoreData(ctx, namespace, planName)

	// === EDGE CASE 6: Resource evicted then re-added with same ID ===
	t.Run("evicted_then_readded", func(t *testing.T) {
		// Cycle 1: Resource exists
		cycle1Data := &Data{
			Target:    targetName,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-ephemeral": map[string]any{"instanceId": "i-ephemeral", "wasRunning": true},
			},
		}
		err := mgr.SaveState(ctx, namespace, planName, targetName, cycle1Data, maxStaleCount, "cycle-001")
		require.NoError(t, err)

		// Cycles 2-4: Resource missing (will be evicted on cycle 4)
		for i := 2; i <= 4; i++ {
			cycleData := &Data{
				Target:    targetName,
				Executor:  "ec2",
				Version:   1,
				CreatedAt: metav1.Now(),
				State:     map[string]any{}, // Empty - resource missing
			}
			err = mgr.SaveState(ctx, namespace, planName, targetName, cycleData, maxStaleCount, fmt.Sprintf("cycle-00%d", i))
			require.NoError(t, err)
		}

		loaded, _ := mgr.Load(ctx, namespace, planName, targetName)
		require.Nil(t, loaded.State["i-ephemeral"], "Resource should be evicted")
		// CycleID is at data level and reflects the last cycle that saved data
		require.Equal(t, "cycle-004", loaded.CycleID, "CycleID should reflect last save cycle")

		// Cycle 5: New instance with same ID appears
		cycle5Data := &Data{
			Target:    targetName,
			Executor:  "ec2",
			Version:   1,
			CreatedAt: metav1.Now(),
			State: map[string]any{
				"i-ephemeral": map[string]any{"instanceId": "i-ephemeral", "wasRunning": true},
			},
		}
		err = mgr.SaveState(ctx, namespace, planName, targetName, cycle5Data, maxStaleCount, "cycle-005")
		require.NoError(t, err)

		loaded, _ = mgr.Load(ctx, namespace, planName, targetName)
		// Should be treated as NEW with fresh cycle ID
		require.NotNil(t, loaded.State["i-ephemeral"])
		require.Equal(t, "cycle-005", loaded.CycleID)
	})
}

func TestManager_Save_ClearsStaleRestoredAnnotationWhenLive(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := NewManager(fakeClient, logr.Discard())
	ctx := context.Background()

	const (
		namespace = "default"
		planName  = "partial-wakeup-plan"
	)

	// Seed two targets under the same hibernation cycle.
	for _, target := range []string{"t1", "t2"} {
		require.NoError(t, mgr.Save(ctx, namespace, planName, target, &Data{
			Target:    target,
			Executor:  "ec2",
			Version:   1,
			IsLive:    true,
			CycleID:   "cyc-1",
			CreatedAt: metav1.Now(),
			State:     map[string]any{"i-1": map[string]any{"wasRunning": true}},
		}))
	}

	// Simulate partial wakeup: only t1 wakes and gets marked restored;
	// UnlockRestoreData does not run because t2 stayed hibernated.
	require.NoError(t, mgr.MarkTargetRestored(ctx, namespace, planName, "t1"))

	var cm corev1.ConfigMap
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      GetRestoreConfigMap(planName),
	}, &cm))
	require.Equal(t, "true", cm.Annotations[wellknown.AnnotationRestoredPrefix+"t1"])

	// Saving non-live data must NOT clear the annotation.
	require.NoError(t, mgr.Save(ctx, namespace, planName, "t1", &Data{
		Target:    "t1",
		Executor:  "ec2",
		Version:   2,
		IsLive:    false,
		CycleID:   "cyc-1",
		CreatedAt: metav1.Now(),
		State:     map[string]any{"i-1": map[string]any{"wasRunning": true}},
	}))
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      GetRestoreConfigMap(planName),
	}, &cm))
	require.Equal(t, "true", cm.Annotations[wellknown.AnnotationRestoredPrefix+"t1"])

	// Re-hibernation persists live data for t1: its stale restored annotation
	// must be removed while CycleID and other targets remain intact.
	require.NoError(t, mgr.Save(ctx, namespace, planName, "t1", &Data{
		Target:    "t1",
		Executor:  "ec2",
		Version:   3,
		IsLive:    true,
		CycleID:   "cyc-1",
		CreatedAt: metav1.Now(),
		State:     map[string]any{"i-1": map[string]any{"wasRunning": true}},
	}))
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      GetRestoreConfigMap(planName),
	}, &cm))
	_, stillAnnotated := cm.Annotations[wellknown.AnnotationRestoredPrefix+"t1"]
	require.False(t, stillAnnotated, "stale restored annotation must be cleared when live restore data is saved")

	loadedT1, err := mgr.Load(ctx, namespace, planName, "t1")
	require.NoError(t, err)
	require.True(t, loadedT1.IsLive)
	require.Equal(t, "cyc-1", loadedT1.CycleID, "CycleID must remain intact until full wakeup unlock")

	loadedT2, err := mgr.Load(ctx, namespace, planName, "t2")
	require.NoError(t, err)
	require.True(t, loadedT2.IsLive)
	require.Equal(t, "cyc-1", loadedT2.CycleID)
}

func TestSaveState_PartialAwakeRehibernatePreservesBaselineAndClearsRestored(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	mgr := NewManager(fakeClient, logr.Discard())
	ctx := context.Background()

	const (
		namespace = "default"
		planName  = "ec2-partial-plan"
		target    = "ec2-fleet"
		cycleID   = "cyc-base"
	)

	// Step 1: Base hibernation captures 5 running EC2 instances.
	baseData := &Data{
		Target:    target,
		Executor:  "ec2",
		Version:   1,
		IsLive:    true,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-01": map[string]any{"instanceId": "i-01", "wasRunning": true},
			"i-02": map[string]any{"instanceId": "i-02", "wasRunning": true},
			"i-03": map[string]any{"instanceId": "i-03", "wasRunning": true},
			"i-04": map[string]any{"instanceId": "i-04", "wasRunning": true},
			"i-05": map[string]any{"instanceId": "i-05", "wasRunning": true},
		},
	}
	require.NoError(t, mgr.SaveState(ctx, namespace, planName, target, baseData, 3, cycleID))

	// Simulate an older/partial restored mark landing on the target.
	require.NoError(t, mgr.MarkTargetRestored(ctx, namespace, planName, target))

	// Step 3: Re-hibernation under the same cycle reports i-01..i-02 running and
	// i-03..i-05 already stopped from Step 1.
	rehibernateData := &Data{
		Target:    target,
		Executor:  "ec2",
		Version:   1,
		IsLive:    true,
		CreatedAt: metav1.Now(),
		State: map[string]any{
			"i-01": map[string]any{"instanceId": "i-01", "wasRunning": true},
			"i-02": map[string]any{"instanceId": "i-02", "wasRunning": true},
			"i-03": map[string]any{"instanceId": "i-03", "wasRunning": false},
			"i-04": map[string]any{"instanceId": "i-04", "wasRunning": false},
			"i-05": map[string]any{"instanceId": "i-05", "wasRunning": false},
		},
	}
	require.NoError(t, mgr.SaveState(ctx, namespace, planName, target, rehibernateData, 3, cycleID))

	// All 5 instances must preserve wasRunning=true with StaleCount=0.
	loaded, err := mgr.Load(ctx, namespace, planName, target)
	require.NoError(t, err)
	require.True(t, loaded.IsLive)
	require.Equal(t, cycleID, loaded.CycleID)
	for _, id := range []string{"i-01", "i-02", "i-03", "i-04", "i-05"} {
		st, ok := loaded.State[id].(map[string]any)
		require.True(t, ok, "instance %s must exist", id)
		require.Equal(t, true, st["wasRunning"], "instance %s must preserve wasRunning=true", id)
		require.Equal(t, 0, loaded.Status[id].StaleCount, "instance %s must not be marked stale", id)
	}

	var cm corev1.ConfigMap
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      GetRestoreConfigMap(planName),
	}, &cm))
	_, hasRestored := cm.Annotations[wellknown.AnnotationRestoredPrefix+target]
	require.False(t, hasRestored, "stale restored annotation must be cleared after re-hibernation")
}
