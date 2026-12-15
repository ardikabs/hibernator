/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// ---------------------------------------------------------------------------
// revertState
// ---------------------------------------------------------------------------

func TestRevertState_Handle_LiveRestoreData_TransitionsToWakingUp(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "cache", Type: "ec2"},
	}
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategySequential

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	// Save live restore data for "db" only.
	err := st.RestoreManager.Save(context.Background(), plan.Namespace, plan.Name, "db", &restore.Data{
		Target:   "db",
		Executor: "rds",
		IsLive:   true,
		State: map[string]any{
			"instance:db-1": map[string]any{"wasRunning": true},
		},
	})
	require.NoError(t, err)

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue, "revertState should request requeue")

	// Verify the queued status update transitions to WakingUp.
	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)
	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)
	assert.Equal(t, hibernatorv1alpha1.PhaseWakingUp, testPlan.Status.Phase)
	assert.Equal(t, hibernatorv1alpha1.OperationWakeUp, testPlan.Status.CurrentOperation)
	assert.Len(t, testPlan.Status.Executions, 2)
	assert.Equal(t, "db", testPlan.Status.Executions[0].Target)
	assert.Equal(t, "cache", testPlan.Status.Executions[1].Target)
	assert.Equal(t, hibernatorv1alpha1.StatePending, testPlan.Status.Executions[0].State)
	assert.Equal(t, hibernatorv1alpha1.StatePending, testPlan.Status.Executions[1].State)

	// Revert annotation must be preserved so idleState can consume it after wakeup.
	var updatedPlan hibernatorv1alpha1.HibernatePlan
	err = c.Get(context.Background(), client.ObjectKeyFromObject(plan), &updatedPlan)
	require.NoError(t, err)
	assert.Equal(t, "true", updatedPlan.Annotations[wellknown.AnnotationRevert])
}

func TestRevertState_Handle_NoLiveRestoreData_StaysErrorAndRemovesAnnotation(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}
	plan.Status.CurrentCycleID = "cycle-001"

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue, "no-op revert should still requeue")

	// Verify the queued status update keeps the plan in Error with a clear message.
	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)
	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)
	assert.Equal(t, hibernatorv1alpha1.PhaseError, testPlan.Status.Phase)
	assert.Contains(t, testPlan.Status.ErrorMessage, "no targets have live restore data")

	// Verify the revert annotation is removed so we don't loop.
	var updatedPlan hibernatorv1alpha1.HibernatePlan
	err = c.Get(context.Background(), client.ObjectKeyFromObject(plan), &updatedPlan)
	require.NoError(t, err)
	assert.Empty(t, updatedPlan.Annotations[wellknown.AnnotationRevert])
}

func TestRevertState_Handle_UsesPlanSnapshotTargets(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "cache", Type: "ec2"},
	}
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID: "cycle-001",
		Targets: []hibernatorv1alpha1.Target{
			{Name: "snapshot-db", Type: "rds"},
		},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	// Save live restore data for the snapshot target, not the live target.
	err := st.RestoreManager.Save(context.Background(), plan.Namespace, plan.Name, "snapshot-db", &restore.Data{
		Target:   "snapshot-db",
		Executor: "rds",
		IsLive:   true,
	})
	require.NoError(t, err)

	h := &revertState{state: st}
	_, err = h.Handle(context.Background())
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)
	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	assert.Equal(t, hibernatorv1alpha1.PhaseWakingUp, testPlan.Status.Phase)
	assert.Len(t, testPlan.Status.Executions, 1)
	assert.Equal(t, "snapshot-db", testPlan.Status.Executions[0].Target)
}

func TestRevertState_Handle_MissingAnnotation_IsNoop(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.False(t, result.Requeue)
	assert.Zero(t, planStatuses(st).Len())
	assert.Equal(t, hibernatorv1alpha1.PhaseError, plan.Status.Phase)
}

func TestRevertState_Handle_SetsOperationTrigger(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}
	plan.Status.CurrentCycleID = "cycle-001"

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	// Save live restore data so the revert proceeds.
	err := st.RestoreManager.Save(context.Background(), plan.Namespace, plan.Name, "db", &restore.Data{
		Target:   "db",
		Executor: "rds",
		IsLive:   true,
	})
	require.NoError(t, err)

	h := &revertState{state: st}
	_, err = h.Handle(context.Background())
	require.NoError(t, err)

	// Verify OperationTrigger is set in the status update.
	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)
	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)
	assert.Equal(t, hibernatorv1alpha1.TriggerRevert, testPlan.Status.OperationTrigger, "revertState should set OperationTrigger=TriggerRevert")
}

// failingReader is a client.Reader whose Get always fails, simulating an
// unreachable API server for the live annotation check.
type failingReader struct {
	client.Reader
	err error
}

func (r failingReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return r.err
}

// A stale informer snapshot can restore a revert annotation the worker already
// consumed (failed revert wakeup). The live API object is the source of truth.
func TestRevertState_Handle_StaleCachedAnnotation_DoesNotRevert(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{{Name: "db", Type: "rds"}}
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.OperationTrigger = ""

	// The API server copy no longer carries the annotation.
	stored := plan.DeepCopy()
	stored.Annotations = nil
	c := newHandlerFakeClient(stored)
	st := newHandlerState(plan, c)

	err := st.RestoreManager.Save(context.Background(), plan.Namespace, plan.Name, "db", &restore.Data{
		Target:   "db",
		Executor: "rds",
		IsLive:   true,
	})
	require.NoError(t, err)

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.False(t, result.Requeue)

	select {
	case <-planStatuses(st).C():
		t.Fatal("no status update must be queued for a stale revert annotation")
	default:
	}
	assert.NotContains(t, plan.Annotations, wellknown.AnnotationRevert,
		"stale annotation must be dropped from the in-memory plan")
	assert.Equal(t, hibernatorv1alpha1.PhaseError, plan.Status.Phase)

	data, err := st.RestoreManager.Load(context.Background(), plan.Namespace, plan.Name, "db")
	require.NoError(t, err)
	require.NotNil(t, data)
	assert.True(t, data.IsLive, "restore data must be untouched")
}

func TestRevertState_Handle_APIReaderError_DoesNotRevert(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{{Name: "db", Type: "rds"}}
	plan.Status.CurrentCycleID = "cycle-001"

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	readErr := errors.New("apiserver unavailable")
	st.APIReader = failingReader{err: readErr}

	err := st.RestoreManager.Save(context.Background(), plan.Namespace, plan.Name, "db", &restore.Data{
		Target:   "db",
		Executor: "rds",
		IsLive:   true,
	})
	require.NoError(t, err)

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.ErrorIs(t, err, readErr)
	assert.False(t, result.Requeue)
	assert.Zero(t, planStatuses(st).Len(), "revert must not proceed on unverified data")
	assert.Equal(t, "true", plan.Annotations[wellknown.AnnotationRevert])
}

func TestRevertState_Handle_PlanGone_IsNoOp(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{{Name: "db", Type: "rds"}}

	// The plan is not stored in the API server.
	c := newHandlerFakeClient()
	st := newHandlerState(plan, c)

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.False(t, result.Requeue)
	assert.Zero(t, planStatuses(st).Len())
}
