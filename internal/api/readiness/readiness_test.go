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
}
