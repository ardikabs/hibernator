/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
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

// ---------------------------------------------------------------------------
// Mid-Hibernating & Suspended-at-Hibernating revert
// ---------------------------------------------------------------------------

func TestRevertState_Handle_HibernatingWithActiveJob_DefersForDrain(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{
			Target:     "db",
			Executor:   "rds",
			State:      hibernatorv1alpha1.StateCompleted,
			LogsRef:    "exec-db",
			FinishedAt: ptr.To(metav1.NewTime(time.Now())),
		},
		{
			Target:   "cache",
			Executor: "ec2",
			State:    hibernatorv1alpha1.StateRunning,
			LogsRef:  "exec-cache", // Active in-flight Job (FinishedAt nil)
		},
		{
			Target:   "worker",
			Executor: "eks",
			State:    hibernatorv1alpha1.StatePending,
		},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.False(t, result.Requeue)
	assert.Greater(t, result.RequeueAfter, time.Duration(0), "should reschedule poll while draining")
	assert.Greater(t, result.TimeoutAfter, time.Duration(0), "should arm drain timeout")
	assert.Equal(t, hibernatorv1alpha1.PhaseHibernating, plan.Status.Phase)
	assert.Zero(t, planStatuses(st).Len(), "must not transition while shutdown job is still running")
}

func TestRevertState_Handle_HibernatingDrained_WithLiveData_TransitionsToWakingUpAndRecordsPartialHistory(t *testing.T) {
	now := time.Now()
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "cache", Type: "ec2"},
	}
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{
			Target:     "db",
			Executor:   "rds",
			State:      hibernatorv1alpha1.StateCompleted,
			LogsRef:    "exec-db",
			StartedAt:  ptr.To(metav1.NewTime(now.Add(-time.Minute))),
			FinishedAt: ptr.To(metav1.NewTime(now)),
		},
		{
			Target:   "cache",
			Executor: "ec2",
			State:    hibernatorv1alpha1.StatePending,
		},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	require.NoError(t, st.RestoreManager.Save(context.Background(), plan.Namespace, plan.Name, "db", &restore.Data{
		Target:   "db",
		Executor: "rds",
		IsLive:   true,
	}))

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue)

	upd := <-planStatuses(st).C()
	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)
	assert.Equal(t, hibernatorv1alpha1.PhaseWakingUp, testPlan.Status.Phase)
	assert.Equal(t, hibernatorv1alpha1.OperationWakeUp, testPlan.Status.CurrentOperation)
	assert.Equal(t, hibernatorv1alpha1.TriggerRevert, testPlan.Status.OperationTrigger)
	require.Len(t, testPlan.Status.ExecutionHistory, 1)
	require.NotNil(t, testPlan.Status.ExecutionHistory[0].ShutdownExecution, "partial shutdown history must be preserved")
	assert.Equal(t, "cycle-001", testPlan.Status.ExecutionHistory[0].CycleID)

	var updatedPlan hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(plan), &updatedPlan))
	assert.Equal(t, "true", updatedPlan.Annotations[wellknown.AnnotationRevert], "revert annotation must stay for idleState")
}

func TestRevertState_Handle_HibernatingDrained_NoLiveData_TransitionsToActiveKeepingAnnotation(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{Target: "db", Executor: "rds", State: hibernatorv1alpha1.StatePending},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue)

	upd := <-planStatuses(st).C()
	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)
	assert.Equal(t, hibernatorv1alpha1.PhaseActive, testPlan.Status.Phase)
	assert.Equal(t, hibernatorv1alpha1.TriggerRevert, testPlan.Status.OperationTrigger)
	assert.Empty(t, testPlan.Status.ErrorMessage)

	// AnnotationRevert remains so idleState immediately consumes it and auto-suspends if off-hours.
	var updatedPlan hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(plan), &updatedPlan))
	assert.Equal(t, "true", updatedPlan.Annotations[wellknown.AnnotationRevert])
}

func TestRevertState_Handle_SuspendedAtHibernating_ClearsSpecSuspendAndTransitionsToWakingUp(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseSuspended)
	plan.Spec.Suspend = true
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert:           "true",
		wellknown.AnnotationSuspendUntil:     time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		wellknown.AnnotationSuspendReason:    "manual halt",
		wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseHibernating),
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "cache", Type: "ec2"},
	}
	plan.Status.CurrentCycleID = "cycle-001"

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	require.NoError(t, st.RestoreManager.Save(context.Background(), plan.Namespace, plan.Name, "db", &restore.Data{
		Target:   "db",
		Executor: "rds",
		IsLive:   true,
	}))

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue)

	var updatedPlan hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(plan), &updatedPlan))
	assert.False(t, updatedPlan.Spec.Suspend, "spec.suspend must be cleared before leaving Suspended")
	assert.NotContains(t, updatedPlan.Annotations, wellknown.AnnotationSuspendUntil)
	assert.NotContains(t, updatedPlan.Annotations, wellknown.AnnotationSuspendReason)
	assert.NotContains(t, updatedPlan.Annotations, wellknown.AnnotationSuspendedAtPhase)
	assert.Equal(t, "true", updatedPlan.Annotations[wellknown.AnnotationRevert])

	upd := <-planStatuses(st).C()
	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)
	assert.Equal(t, hibernatorv1alpha1.PhaseWakingUp, testPlan.Status.Phase)
	assert.Equal(t, hibernatorv1alpha1.TriggerRevert, testPlan.Status.OperationTrigger)
}

func TestRevertState_Handle_SuspendedAnnotationOnly_LeavesSpecUntouched(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseSuspended)
	plan.Spec.Suspend = false
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert:           "true",
		wellknown.AnnotationSuspendUntil:     time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		wellknown.AnnotationSuspendReason:    "gitops halt",
		wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseHibernating),
	}
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}
	plan.Status.CurrentCycleID = "cycle-001"

	var patches []string
	c := newPatchRecordingClient(&patches, plan)
	st := newHandlerState(plan, c)

	require.NoError(t, st.RestoreManager.Save(context.Background(), plan.Namespace, plan.Name, "db", &restore.Data{
		Target:   "db",
		Executor: "rds",
		IsLive:   true,
	}))

	h := &revertState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue)

	require.NotEmpty(t, patches)
	for _, p := range patches {
		assert.NotContains(t, p, `"spec"`, "annotation-only suspension must not patch spec")
	}

	var updatedPlan hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(plan), &updatedPlan))
	assert.False(t, updatedPlan.Spec.Suspend)
	assert.NotContains(t, updatedPlan.Annotations, wellknown.AnnotationSuspendUntil)
	assert.NotContains(t, updatedPlan.Annotations, wellknown.AnnotationSuspendedAtPhase)
	assert.Equal(t, "true", updatedPlan.Annotations[wellknown.AnnotationRevert])
}

func TestRevertState_OnDeadline_TransitionsToErrorAndClearsRevert(t *testing.T) {
	now := time.Now()
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRevert: "true",
	}
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{
			Target:    "db",
			Executor:  "rds",
			State:     hibernatorv1alpha1.StateRunning,
			LogsRef:   "exec-db",
			StartedAt: ptr.To(metav1.NewTime(now.Add(-30 * time.Minute))),
		},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &revertState{state: st}
	result, err := h.OnDeadline(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue)

	var updatedPlan hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(plan), &updatedPlan))
	assert.NotContains(t, updatedPlan.Annotations, wellknown.AnnotationRevert, "revert annotation must be cleared on drain timeout")

	upd := <-planStatuses(st).C()
	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)
	assert.Equal(t, hibernatorv1alpha1.PhaseError, testPlan.Status.Phase)
	assert.Contains(t, testPlan.Status.ErrorMessage, "revert drain timeout")
	assert.Empty(t, testPlan.Status.OperationTrigger)
	require.Len(t, testPlan.Status.ExecutionHistory, 1)
	require.NotNil(t, testPlan.Status.ExecutionHistory[0].ShutdownExecution)
}
