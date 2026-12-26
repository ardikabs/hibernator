/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package readiness

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func mustMarshalRestoreData(t *testing.T, data restore.Data) string {
	t.Helper()
	b, err := json.Marshal(data)
	require.NoError(t, err)
	return string(b)
}

func TestSummarize(t *testing.T) {
	captured := metav1.NewTime(time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC))

	t.Run("nil plan or no targets returns unknown", func(t *testing.T) {
		got := Summarize(nil, nil)
		assert.Equal(t, StatusUnknown, got.Status)
		assert.Empty(t, got.Targets)

		got = Summarize(&hibernatorv1alpha1.HibernatePlan{}, nil)
		assert.Equal(t, StatusUnknown, got.Status)
	})

	t.Run("missing configmap yields unknown for all targets", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db", Type: "rds"},
					{Name: "eks", Type: "eks"},
				},
			},
		}

		got := Summarize(plan, nil)
		assert.Equal(t, StatusUnknown, got.Status)
		require.Len(t, got.Targets, 2)
		assert.Equal(t, StatusUnknown, got.Targets[0].Status)
		assert.False(t, got.Targets[0].HasRestoreData)
		assert.Equal(t, "restore ConfigMap not found", got.Targets[0].Message)
	})

	t.Run("all targets live and non-empty yields ready", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db", Type: "rds"},
					{Name: "eks", Type: "eks"},
				},
			},
		}
		cm := &corev1.ConfigMap{
			Data: map[string]string{
				"db.json": mustMarshalRestoreData(t, restore.Data{
					Target:     "db",
					Executor:   "rds",
					IsLive:     true,
					CycleID:    "cyc-1",
					CapturedAt: &captured,
					State:      map[string]any{"instance:db-1": map[string]any{"wasRunning": true}},
					Status: map[string]restore.ResourceStatus{
						"instance:db-1": {StaleCount: 1},
					},
				}),
				"eks.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "eks",
					Executor: "eks",
					IsLive:   true,
					CycleID:  "cyc-1",
					State:    map[string]any{"ng-1": map[string]any{"desired": 3}},
				}),
			},
		}

		got := Summarize(plan, cm)
		assert.Equal(t, StatusReady, got.Status)
		require.Len(t, got.Targets, 2)
		assert.Equal(t, StatusReady, got.Targets[0].Status)
		assert.True(t, got.Targets[0].HasRestoreData)
		assert.True(t, got.Targets[0].IsLive)
		assert.Equal(t, 1, got.Targets[0].ResourceCount)
		assert.Equal(t, []string{"instance:db-1"}, got.Targets[0].StaleKeys)
		assert.Equal(t, "cyc-1", got.Targets[0].CycleID)
		require.NotNil(t, got.Targets[0].CapturedAt)
		assert.True(t, captured.Time.Equal(got.Targets[0].CapturedAt.Time))
		assert.Equal(t, StatusReady, got.Targets[1].Status)
	})

	t.Run("non-live, excluded, and empty targets yield degraded", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db-stale", Type: "rds"},
					{Name: "ec2-pruned", Type: "ec2"},
					{Name: "eks-empty", Type: "eks"},
				},
			},
		}
		cm := &corev1.ConfigMap{
			Data: map[string]string{
				"db-stale.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "db-stale",
					Executor: "rds",
					IsLive:   false,
					State:    map[string]any{"instance:db-1": map[string]any{}},
				}),
				"ec2-pruned.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "ec2-pruned",
					Executor: "ec2",
					IsLive:   true,
					State: map[string]any{
						"i-2": map[string]any{},
						"i-1": map[string]any{},
					},
					Status: map[string]restore.ResourceStatus{
						"i-2": {Excluded: true},
						"i-1": {Excluded: true},
					},
				}),
				"eks-empty.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "eks-empty",
					Executor: "eks",
					IsLive:   true,
				}),
			},
		}

		got := Summarize(plan, cm)
		assert.Equal(t, StatusDegraded, got.Status)
		assert.Equal(t, StatusDegraded, got.Targets[0].Status)
		assert.Equal(t, "restore data is not live", got.Targets[0].Message)
		assert.Equal(t, StatusDegraded, got.Targets[1].Status)
		assert.Equal(t, []string{"i-1", "i-2"}, got.Targets[1].ExcludedKeys)
		assert.Equal(t, StatusDegraded, got.Targets[2].Status)
		assert.Equal(t, "restore data contains 0 resources", got.Targets[2].Message)
	})

	t.Run("mixed ready and missing or malformed yields degraded", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db", Type: "rds"},
					{Name: "bad", Type: "ec2"},
					{Name: "missing", Type: "eks"},
				},
			},
		}
		cm := &corev1.ConfigMap{
			Data: map[string]string{
				"db.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "db",
					Executor: "rds",
					IsLive:   true,
					State:    map[string]any{"instance:db-1": map[string]any{}},
				}),
				"bad.json": "{not-json",
			},
		}

		got := Summarize(plan, cm)
		assert.Equal(t, StatusDegraded, got.Status)
		assert.Equal(t, StatusReady, got.Targets[0].Status)
		assert.Equal(t, StatusUnknown, got.Targets[1].Status)
		assert.False(t, got.Targets[1].HasRestoreData)
		assert.Contains(t, got.Targets[1].Message, "malformed restore data")
		assert.Equal(t, StatusUnknown, got.Targets[2].Status)
	})

	t.Run("waking up targets marked restored are not degraded", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db", Type: "rds"},
					{Name: "eks", Type: "eks"},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{
				Phase: hibernatorv1alpha1.PhaseWakingUp,
			},
		}
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					wellknown.AnnotationRestoredPrefix + "db": "true",
				},
			},
			Data: map[string]string{
				"db.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "db",
					Executor: "rds",
					IsLive:   false,
					CycleID:  "cyc-1",
					State:    map[string]any{"instance:db-1": map[string]any{"wasRunning": true}},
				}),
				"eks.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "eks",
					Executor: "eks",
					IsLive:   true,
					CycleID:  "cyc-1",
					State:    map[string]any{"ng-1": map[string]any{"desired": 3}},
				}),
			},
		}

		got := Summarize(plan, cm)
		assert.Equal(t, StatusReady, got.Status)
		assert.Equal(t, "1/2 target(s) ready (1 restored)", got.Summary)
		require.Len(t, got.Targets, 2)
		assert.Equal(t, StatusRestored, got.Targets[0].Status)
		assert.Equal(t, StatusReady, got.Targets[1].Status)

		// Once all targets have been marked restored during wakeup, plan status becomes Restored.
		cm.Annotations[wellknown.AnnotationRestoredPrefix+"eks"] = "true"
		cm.Data["eks.json"] = mustMarshalRestoreData(t, restore.Data{
			Target:   "eks",
			Executor: "eks",
			IsLive:   false,
			CycleID:  "cyc-1",
			State:    map[string]any{"ng-1": map[string]any{"desired": 3}},
		})
		gotAll := Summarize(plan, cm)
		assert.Equal(t, StatusRestored, gotAll.Status)
		assert.Equal(t, "all 2 target(s) restored", gotAll.Summary)
		assert.Equal(t, StatusRestored, gotAll.Targets[0].Status)
		assert.Equal(t, StatusRestored, gotAll.Targets[1].Status)
	})

	t.Run("waking up with un-restored non-live target stays degraded", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db", Type: "rds"},
					{Name: "eks", Type: "eks"},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{
				Phase: hibernatorv1alpha1.PhaseWakingUp,
			},
		}
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					wellknown.AnnotationRestoredPrefix + "db": "true",
				},
			},
			Data: map[string]string{
				"db.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "db",
					Executor: "rds",
					IsLive:   false,
					State:    map[string]any{"instance:db-1": map[string]any{}},
				}),
				"eks.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "eks",
					Executor: "eks",
					IsLive:   false,
					State:    map[string]any{"ng-1": map[string]any{}},
				}),
			},
		}

		got := Summarize(plan, cm)
		assert.Equal(t, StatusDegraded, got.Status)
		assert.Equal(t, "0/2 target(s) ready (1 restored, 1 degraded, 0 unknown)", got.Summary)
		assert.Equal(t, StatusRestored, got.Targets[0].Status)
		assert.Equal(t, StatusDegraded, got.Targets[1].Status)
	})

	t.Run("active plan with consumed restore data yields restored instead of degraded", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db", Type: "rds"},
					{Name: "eks", Type: "eks"},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{
				Phase: hibernatorv1alpha1.PhaseActive,
			},
		}
		cm := &corev1.ConfigMap{
			Data: map[string]string{
				"db.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "db",
					Executor: "rds",
					IsLive:   false,
					State:    map[string]any{"instance:db-1": map[string]any{"wasRunning": true}},
				}),
				"eks.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "eks",
					Executor: "eks",
					IsLive:   false,
					State:    map[string]any{"ng-1": map[string]any{"desired": 3}},
				}),
			},
		}

		got := Summarize(plan, cm)
		assert.Equal(t, StatusRestored, got.Status)
		assert.Contains(t, got.Summary, "all 2 target(s) restored")
		assert.Equal(t, StatusRestored, got.Targets[0].Status)
		assert.Equal(t, StatusRestored, got.Targets[1].Status)

		// Adding a new uncaptured target to an active plan stays Restored rather than Degraded.
		plan.Spec.Targets = append(plan.Spec.Targets, hibernatorv1alpha1.Target{Name: "cache", Type: "ec2"})
		gotWithNew := Summarize(plan, cm)
		assert.Equal(t, StatusRestored, gotWithNew.Status)
		assert.Equal(t, "2/3 target(s) restored (1 not yet captured)", gotWithNew.Summary)
		assert.Equal(t, StatusUnknown, gotWithNew.Targets[2].Status)
	})

	t.Run("suspended plan follows suspended-at-phase for non-live data", func(t *testing.T) {
		cm := &corev1.ConfigMap{
			Data: map[string]string{
				"db.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "db",
					Executor: "rds",
					IsLive:   false,
					State:    map[string]any{"instance:db-1": map[string]any{}},
				}),
			},
		}

		suspendedActive := &hibernatorv1alpha1.HibernatePlan{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseActive),
				},
			},
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{{Name: "db", Type: "rds"}},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{
				Phase: hibernatorv1alpha1.PhaseSuspended,
			},
		}
		assert.Equal(t, StatusRestored, Summarize(suspendedActive, cm).Status)

		suspendedHibernated := suspendedActive.DeepCopy()
		suspendedHibernated.Annotations[wellknown.AnnotationSuspendedAtPhase] = string(hibernatorv1alpha1.PhaseHibernated)
		assert.Equal(t, StatusDegraded, Summarize(suspendedHibernated, cm).Status)
	})

	t.Run("hibernated plan with live data ignores stale restored annotation", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db", Type: "rds"},
					{Name: "eks", Type: "eks"},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{
				Phase: hibernatorv1alpha1.PhaseHibernated,
			},
		}
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					wellknown.AnnotationRestoredPrefix + "db": "true",
				},
			},
			Data: map[string]string{
				"db.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "db",
					Executor: "rds",
					IsLive:   true,
					CycleID:  "cyc-1",
					State:    map[string]any{"instance:db-1": map[string]any{"wasRunning": true}},
				}),
				"eks.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "eks",
					Executor: "eks",
					IsLive:   true,
					CycleID:  "cyc-1",
					State:    map[string]any{"ng-1": map[string]any{"desired": 3}},
				}),
			},
		}

		got := Summarize(plan, cm)
		assert.Equal(t, StatusReady, got.Status)
		assert.Equal(t, "all 2 target(s) have live restore data", got.Summary)
		require.Len(t, got.Targets, 2)
		assert.Equal(t, StatusReady, got.Targets[0].Status)
		assert.Equal(t, "1 resource(s) ready to restore", got.Targets[0].Message)
		assert.Equal(t, StatusReady, got.Targets[1].Status)
	})

	t.Run("hibernated plan with non-live data and stale restored annotation is degraded", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db", Type: "rds"},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{
				Phase: hibernatorv1alpha1.PhaseHibernated,
			},
		}
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					wellknown.AnnotationRestoredPrefix + "db": "true",
				},
			},
			Data: map[string]string{
				"db.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "db",
					Executor: "rds",
					IsLive:   false,
					CycleID:  "cyc-1",
					State:    map[string]any{"instance:db-1": map[string]any{"wasRunning": true}},
				}),
			},
		}

		got := Summarize(plan, cm)
		assert.Equal(t, StatusDegraded, got.Status)
		require.Len(t, got.Targets, 1)
		assert.Equal(t, StatusDegraded, got.Targets[0].Status)
		assert.Equal(t, "restore data is not live", got.Targets[0].Message)
	})

	t.Run("active plan after partial wakeup uses previous-wakeup message", func(t *testing.T) {
		plan := &hibernatorv1alpha1.HibernatePlan{
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Targets: []hibernatorv1alpha1.Target{
					{Name: "db", Type: "rds"},
					{Name: "eks", Type: "eks"},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{
				Phase: hibernatorv1alpha1.PhaseActive,
			},
		}
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					wellknown.AnnotationRestoredPrefix + "db": "true",
				},
			},
			Data: map[string]string{
				"db.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "db",
					Executor: "rds",
					IsLive:   false,
					CycleID:  "cyc-1",
					State:    map[string]any{"instance:db-1": map[string]any{"wasRunning": true}},
				}),
				"eks.json": mustMarshalRestoreData(t, restore.Data{
					Target:   "eks",
					Executor: "eks",
					IsLive:   true,
					CycleID:  "cyc-1",
					State:    map[string]any{"ng-1": map[string]any{"desired": 3}},
				}),
			},
		}

		got := Summarize(plan, cm)
		assert.Equal(t, StatusReady, got.Status)
		require.Len(t, got.Targets, 2)
		assert.Equal(t, StatusRestored, got.Targets[0].Status)
		assert.Equal(t, "restore data consumed by previous wakeup; fresh state will be captured on next hibernation", got.Targets[0].Message)
		assert.Equal(t, StatusReady, got.Targets[1].Status)
	})
}
