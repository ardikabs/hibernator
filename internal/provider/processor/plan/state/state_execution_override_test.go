/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/scheduler"
)

// ---------------------------------------------------------------------------
// buildEffectivePlan
// ---------------------------------------------------------------------------

func TestBuildEffectivePlan_NoActiveException_ReturnsNil(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	ep := st.buildEffectivePlan(plan)
	assert.Nil(t, ep)
}

func TestBuildEffectivePlan_AwakeException_ReturnsNil(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "awake-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionAwake,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Disabled: true},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	ep := st.buildEffectivePlan(plan)
	assert.Nil(t, ep, "awake exceptions should not have effective plan")
}

func TestBuildEffectivePlan_ParameterOverride(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds", Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"env":"prod"}`)}},
	}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"env":"event"}`)}},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	// Effective plan should have the overridden parameter
	require.Len(t, ep.Spec.Targets, 1)
	require.NotNil(t, ep.Spec.Targets[0].Parameters)
	assert.Equal(t, `{"env":"event"}`, string(ep.Spec.Targets[0].Parameters.Raw))

	// Original plan should be unchanged
	require.NotNil(t, plan.Spec.Targets[0].Parameters)
	assert.Equal(t, `{"env":"prod"}`, string(plan.Spec.Targets[0].Parameters.Raw))
}

func TestBuildEffectivePlan_DisabledTarget(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "app", Type: "eks"},
	}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Disabled: true},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	// Disabled targets stay listed (D1); they are seeded skipped at transition.
	require.Len(t, ep.Spec.Targets, 2)
	assert.Equal(t, "db", ep.Spec.Targets[0].Name)
	assert.Equal(t, "app", ep.Spec.Targets[1].Name)

	// Original plan should be unchanged
	require.Len(t, plan.Spec.Targets, 2)
	assert.Equal(t, "db", plan.Spec.Targets[0].Name)
	assert.Equal(t, "app", plan.Spec.Targets[1].Name)
}

func TestBuildEffectivePlan_StrategyOverride(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Execution.Strategy = hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategyParallel}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	// Effective plan should have the overridden strategy
	assert.Equal(t, hibernatorv1alpha1.StrategySequential, ep.Spec.Execution.Strategy.Type)

	// Original plan should be unchanged
	assert.Equal(t, hibernatorv1alpha1.StrategyParallel, plan.Spec.Execution.Strategy.Type)
}

func TestBuildEffectivePlan_BehaviorOverride(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Behavior = hibernatorv1alpha1.Behavior{Mode: hibernatorv1alpha1.BehaviorStrict}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Behavior: &hibernatorv1alpha1.Behavior{Mode: hibernatorv1alpha1.BehaviorBestEffort},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	// Effective plan should have the overridden behavior
	assert.Equal(t, hibernatorv1alpha1.BehaviorBestEffort, ep.Spec.Behavior.Mode)

	// Original plan should be unchanged
	assert.Equal(t, hibernatorv1alpha1.BehaviorStrict, plan.Spec.Behavior.Mode)
}

func TestBuildEffectivePlan_StatusPreserved(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.CurrentStageIndex = 2

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	// Effective plan should preserve the status
	assert.Equal(t, "cycle-001", ep.Status.CurrentCycleID)
	assert.Equal(t, 2, ep.Status.CurrentStageIndex)
}

// ---------------------------------------------------------------------------
// findActiveExceptionOverride
// ---------------------------------------------------------------------------

func TestFindActiveExceptionOverride_MostRecentWins(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)

	olderExc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "older-exc",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(time.Now().Add(-1 * time.Hour)),
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
		},
	}

	newerExc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "newer-exc",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(time.Now()),
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategyDAG},
			},
		},
	}

	c := newHandlerFakeClient(plan, olderExc, newerExc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*olderExc, *newerExc}

	result := st.findActiveExceptionOverride()
	require.NotNil(t, result)
	assert.Equal(t, "newer-exc", result.Name, "most recent exception should be selected")
}

// ---------------------------------------------------------------------------
// validateRuntimeOverrides
// ---------------------------------------------------------------------------

func TestValidateRuntimeOverrides_Valid(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}
	plan.Status.CurrentStageIndex = 0

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"selector":{"instanceIds":["my-db"]}}`)}},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	// Build effective plan for validation
	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	err := st.validateRuntimeOverrides(nil, st.Log, ep)
	assert.NoError(t, err)
}

func TestValidateRuntimeOverrides_InvalidParameters(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}
	plan.Status.CurrentStageIndex = 0

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"invalid":"params"}`)}},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	err := st.validateRuntimeOverrides(nil, st.Log, ep)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "db")
}

func TestValidateRuntimeOverrides_NotAtStageZero(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}
	plan.Status.CurrentStageIndex = 1

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"invalid":"params"}`)}},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	// Build effective plan
	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	// validateRuntimeOverrides validates regardless of stage index.
	// The stage-0 guard is in execute(), not in validateRuntimeOverrides.
	err := st.validateRuntimeOverrides(nil, st.Log, ep)
	assert.Error(t, err, "runtime validation should always validate parameters")
}

// ---------------------------------------------------------------------------
// Fresh cycle semantics
// ---------------------------------------------------------------------------

func TestTransitionToHibernating_NoOverride_AppliedExceptionOverrideEmpty(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &idleState{state: st}
	_, err := h.transitionToHibernating(nil, st.Log, false, hibernatorv1alpha1.TriggerSchedule)
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	// AppliedExceptionOverride should be empty when no override is applied
	assert.Empty(t, testPlan.Status.AppliedExceptionOverride)
	assert.Equal(t, hibernatorv1alpha1.PhaseHibernating, testPlan.Status.Phase)
}

func TestTransitionToHibernating_UsesEffectivePlanTargets(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "app", Type: "eks"},
	}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Disabled: true},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	h := &idleState{state: st}
	_, err := h.transitionToHibernating(nil, st.Log, false, hibernatorv1alpha1.TriggerSchedule)
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	// Executions cover all targets; disabled "db" is seeded skipped (D1)
	require.Len(t, testPlan.Status.Executions, 2)
	assert.Equal(t, "db", testPlan.Status.Executions[0].Target)
	assert.Equal(t, hibernatorv1alpha1.StateSkipped, testPlan.Status.Executions[0].State)
	assert.Contains(t, testPlan.Status.Executions[0].Message, "Skipped: disabled by exception override-exc")
	assert.Equal(t, "app", testPlan.Status.Executions[1].Target)
	assert.Equal(t, hibernatorv1alpha1.StatePending, testPlan.Status.Executions[1].State)

	// AppliedExceptionOverride should be recorded
	assert.Equal(t, "override-exc", testPlan.Status.AppliedExceptionOverride)

	// Original plan should not be mutated
	require.Len(t, plan.Spec.Targets, 2)
	assert.Equal(t, "db", plan.Spec.Targets[0].Name)
	assert.Equal(t, "app", plan.Spec.Targets[1].Name)
}

func TestTransitionToWakingUp_UsesPlanSnapshotTargets(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernated)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "app", Type: "eks"},
	}
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID:       "cycle-001",
		ExceptionName: "override-exc",
		Targets: []hibernatorv1alpha1.Target{
			{Name: "app", Type: "eks"},
		},
	}
	plan.Status.AppliedExceptionOverride = "override-exc"

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &idleState{state: st}
	_, err := h.transitionToWakingUp(st.Log, hibernatorv1alpha1.TriggerSchedule)
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	// Executions should be built from plan snapshot (only "app", not "db")
	require.Len(t, testPlan.Status.Executions, 1)
	assert.Equal(t, "app", testPlan.Status.Executions[0].Target)

	// AppliedExceptionOverride should be preserved from hibernation
	assert.Equal(t, "override-exc", testPlan.Status.AppliedExceptionOverride)
}

// ---------------------------------------------------------------------------
// Full override: targetOverrides + executionOverride
// ---------------------------------------------------------------------------
// Webhook override validation (via executorparams)
// ---------------------------------------------------------------------------

func TestBuildEffectivePlan_UnknownTarget_Skipped(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "nonexistent", Disabled: true},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	// Non-existent target override should be skipped
	require.Len(t, ep.Spec.Targets, 1)
	assert.Equal(t, "db", ep.Spec.Targets[0].Name)
}

// ---------------------------------------------------------------------------
// Full override: targetOverrides + executionOverride
// ---------------------------------------------------------------------------

func TestBuildEffectivePlan_FullOverride(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds", Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"env":"prod"}`)}},
		{Name: "app", Type: "eks", Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"cluster":"prod"}`)}},
	}
	plan.Spec.Execution.Strategy = hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategyParallel}
	plan.Spec.Behavior = hibernatorv1alpha1.Behavior{Mode: hibernatorv1alpha1.BehaviorStrict}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Disabled: true},
				{TargetName: "app", Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"cluster":"event"}`)}},
			},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
				Behavior: &hibernatorv1alpha1.Behavior{Mode: hibernatorv1alpha1.BehaviorBestEffort},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	ep := st.buildEffectivePlan(plan)
	require.NotNil(t, ep)

	// Effective plan should have:
	// - Both targets ("db" stays listed; seeded skipped at transition, D1)
	// - "app" parameters overridden
	// - Strategy changed to Sequential
	// - Behavior changed to BestEffort
	require.Len(t, ep.Spec.Targets, 2)
	assert.Equal(t, "db", ep.Spec.Targets[0].Name)
	assert.Equal(t, "app", ep.Spec.Targets[1].Name)
	require.NotNil(t, ep.Spec.Targets[1].Parameters)
	assert.Equal(t, `{"cluster":"event"}`, string(ep.Spec.Targets[1].Parameters.Raw))
	assert.Equal(t, hibernatorv1alpha1.StrategySequential, ep.Spec.Execution.Strategy.Type)
	assert.Equal(t, hibernatorv1alpha1.BehaviorBestEffort, ep.Spec.Behavior.Mode)

	// Original plan should be unchanged
	require.Len(t, plan.Spec.Targets, 2)
	assert.Equal(t, "db", plan.Spec.Targets[0].Name)
	assert.Equal(t, "app", plan.Spec.Targets[1].Name)
	assert.Equal(t, hibernatorv1alpha1.StrategyParallel, plan.Spec.Execution.Strategy.Type)
	assert.Equal(t, hibernatorv1alpha1.BehaviorStrict, plan.Spec.Behavior.Mode)
}

// ---------------------------------------------------------------------------
// PlanSnapshot
// ---------------------------------------------------------------------------

func TestEffectivePlan_UsesSnapshot_WhenCycleIDMatches(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID:       "cycle-001",
		ExceptionName: "override-exc",
		Targets: []hibernatorv1alpha1.Target{
			{Name: "snap-target", Type: "rds"},
		},
		Execution: hibernatorv1alpha1.Execution{
			Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
		},
		Behavior: hibernatorv1alpha1.Behavior{Mode: hibernatorv1alpha1.BehaviorBestEffort},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	effective := st.effectivePlan(plan)
	require.NotNil(t, effective)
	assert.Equal(t, "snap-target", effective.Spec.Targets[0].Name)
	assert.Equal(t, hibernatorv1alpha1.StrategySequential, effective.Spec.Execution.Strategy.Type)
	assert.Equal(t, hibernatorv1alpha1.BehaviorBestEffort, effective.Spec.Behavior.Mode)
}

func TestEffectivePlan_FallsBackToBuildEffectivePlan_WhenNoSnapshot(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}
	plan.Status.CurrentCycleID = "cycle-001"

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Disabled: true},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	effective := st.effectivePlan(plan)
	require.NotNil(t, effective)
	// Disabled targets stay listed (D1); skipping happens at transition.
	require.Len(t, effective.Spec.Targets, 1)
	assert.Equal(t, "db", effective.Spec.Targets[0].Name)
}

func TestFindActiveExceptionOverride_SkipsDeletionTimestamp(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	now := time.Now()

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "override-exc",
			Namespace:         "default",
			DeletionTimestamp: &metav1.Time{Time: now},
			Finalizers:        []string{"hibernator.ardikabs.com/exception-finalizer"},
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: now.Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: now.Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	result := st.findActiveExceptionOverride()
	assert.Nil(t, result, "exception with DeletionTimestamp should be skipped")
}

func TestTransitionToHibernating_CapturesPlanSnapshot(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "app", Type: "eks"},
	}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Disabled: true},
			},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	h := &idleState{state: st}
	_, err := h.transitionToHibernating(nil, st.Log, false, hibernatorv1alpha1.TriggerSchedule)
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	require.NotNil(t, testPlan.Status.PlanSnapshot)
	assert.Equal(t, "override-exc", testPlan.Status.PlanSnapshot.ExceptionName)
	assert.Equal(t, hibernatorv1alpha1.StrategySequential, testPlan.Status.PlanSnapshot.Execution.Strategy.Type)
	// Snapshot keeps the full target list (D1); "db" is seeded skipped in Executions.
	require.Len(t, testPlan.Status.PlanSnapshot.Targets, 2)
	require.Len(t, testPlan.Status.Executions, 2)
	assert.Equal(t, "db", testPlan.Status.Executions[0].Target)
	assert.Equal(t, hibernatorv1alpha1.StateSkipped, testPlan.Status.Executions[0].State)
	assert.Contains(t, testPlan.Status.Executions[0].Message, "Skipped: disabled by exception override-exc")
	assert.Equal(t, "app", testPlan.Status.Executions[1].Target)
	assert.Equal(t, hibernatorv1alpha1.StatePending, testPlan.Status.Executions[1].State)
}

func TestHibernatingState_Finalize_PreservesPlanSnapshot(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID:       "cycle-001",
		ExceptionName: "override-exc",
	}
	plan.Status.AppliedExceptionOverride = "override-exc"
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{Target: "db", State: hibernatorv1alpha1.StateCompleted},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	h := &hibernatingState{state: st}

	h.finalize(nil, st.Log, scheduler.ExecutionPlan{})

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	assert.NotNil(t, testPlan.Status.PlanSnapshot)
	assert.Equal(t, "override-exc", testPlan.Status.PlanSnapshot.ExceptionName)
	assert.Equal(t, "override-exc", testPlan.Status.AppliedExceptionOverride)
}

func TestWakingUpState_Finalize_PreservesPlanSnapshot(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID:       "cycle-001",
		ExceptionName: "override-exc",
	}
	plan.Status.AppliedExceptionOverride = "override-exc"
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{Target: "db", State: hibernatorv1alpha1.StateCompleted},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	h := &wakingUpState{state: st}

	h.finalize(nil, st.Log, scheduler.ExecutionPlan{})

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	assert.NotNil(t, testPlan.Status.PlanSnapshot)
	assert.Equal(t, "override-exc", testPlan.Status.PlanSnapshot.ExceptionName)
	assert.Equal(t, "override-exc", testPlan.Status.AppliedExceptionOverride)
}

func TestSetError_KeepsPlanSnapshot(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID:       "cycle-001",
		ExceptionName: "override-exc",
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	st.setError(nil, fmt.Errorf("test error"))

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	assert.Equal(t, hibernatorv1alpha1.PhaseError, testPlan.Status.Phase)
	require.NotNil(t, testPlan.Status.PlanSnapshot)
	assert.Equal(t, "override-exc", testPlan.Status.PlanSnapshot.ExceptionName)
	assert.Equal(t, "cycle-001", testPlan.Status.PlanSnapshot.CycleID)
}

func TestHandleRetry_UsesPlanSnapshot(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
	}
	plan.Spec.Execution.Strategy = hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategyParallel}
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID:       "cycle-001",
		ExceptionName: "override-exc",
		Targets: []hibernatorv1alpha1.Target{
			{Name: "snap-target", Type: "rds"},
		},
		Execution: hibernatorv1alpha1.Execution{
			Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
		},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	h := &recoveryState{state: st}

	_, err := h.handleRetry(nil, st.Log, fmt.Errorf("test error"))
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	assert.Equal(t, hibernatorv1alpha1.PhaseHibernating, testPlan.Status.Phase)
	// PlanSnapshot should still be present after retry transition
	require.NotNil(t, testPlan.Status.PlanSnapshot)
	assert.Equal(t, "override-exc", testPlan.Status.PlanSnapshot.ExceptionName)
}

func TestTransitionToWakingUp_ReusesPlanSnapshot(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernated)
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID:       "cycle-001",
		ExceptionName: "override-exc",
		Targets: []hibernatorv1alpha1.Target{
			{Name: "db", Type: "rds"},
		},
		Execution: hibernatorv1alpha1.Execution{
			Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
		},
	}
	plan.Status.AppliedExceptionOverride = "override-exc"
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "app", Type: "eks"},
		{Name: "db", Type: "rds"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	i := &idleState{state: st}

	_, err := i.transitionToWakingUp(st.Log, hibernatorv1alpha1.TriggerSchedule)
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	assert.Equal(t, hibernatorv1alpha1.PhaseWakingUp, testPlan.Status.Phase)
	// Should reuse snapshot targets (only "db"), not live spec targets ("app" + "db")
	require.Len(t, testPlan.Status.Executions, 1)
	assert.Equal(t, "db", testPlan.Status.Executions[0].Target)
	// Snapshot and override should be preserved
	require.NotNil(t, testPlan.Status.PlanSnapshot)
	assert.Equal(t, "override-exc", testPlan.Status.PlanSnapshot.ExceptionName)
	assert.Equal(t, "override-exc", testPlan.Status.AppliedExceptionOverride)
}

func TestTransitionToWakingUp_FallsBackToLiveWhenNoSnapshot(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernated)
	plan.Status.CurrentCycleID = "cycle-001"
	// No PlanSnapshot set
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "app", Type: "eks"},
		{Name: "db", Type: "rds"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	i := &idleState{state: st}

	_, err := i.transitionToWakingUp(st.Log, hibernatorv1alpha1.TriggerSchedule)
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	assert.Equal(t, hibernatorv1alpha1.PhaseWakingUp, testPlan.Status.Phase)
	// Should use live spec targets
	require.Len(t, testPlan.Status.Executions, 2)
	assert.Equal(t, "app", testPlan.Status.Executions[0].Target)
	assert.Equal(t, "db", testPlan.Status.Executions[1].Target)
}

func TestTransitionToHibernating_FreshSnapshot(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Status.CurrentCycleID = "cycle-001"
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID:       "cycle-001",
		ExceptionName: "old-exc",
		Targets: []hibernatorv1alpha1.Target{
			{Name: "db", Type: "rds"},
		},
	}
	plan.Status.AppliedExceptionOverride = "old-exc"
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "app", Type: "eks"},
		{Name: "db", Type: "rds"},
	}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "new-exc", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "app", Disabled: true},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	i := &idleState{state: st}
	_, err := i.transitionToHibernating(nil, st.Log, true, hibernatorv1alpha1.TriggerSchedule)
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	assert.Equal(t, hibernatorv1alpha1.PhaseHibernating, testPlan.Status.Phase)
	// Fresh cycle keeps the full target list; "app" is seeded skipped (D1).
	require.Len(t, testPlan.Status.Executions, 2)
	assert.Equal(t, "app", testPlan.Status.Executions[0].Target)
	assert.Equal(t, hibernatorv1alpha1.StateSkipped, testPlan.Status.Executions[0].State)
	assert.Contains(t, testPlan.Status.Executions[0].Message, "Skipped: disabled by exception new-exc")
	assert.Equal(t, "db", testPlan.Status.Executions[1].Target)
	assert.Equal(t, hibernatorv1alpha1.StatePending, testPlan.Status.Executions[1].State)
	// New cycle ID and snapshot from live exception
	assert.NotEqual(t, "cycle-001", testPlan.Status.CurrentCycleID)
	assert.Equal(t, "new-exc", testPlan.Status.AppliedExceptionOverride)
	require.NotNil(t, testPlan.Status.PlanSnapshot)
	assert.Equal(t, "new-exc", testPlan.Status.PlanSnapshot.ExceptionName)
	assert.Equal(t, testPlan.Status.CurrentCycleID, testPlan.Status.PlanSnapshot.CycleID)
}

func TestEffectivePlan_AwakeOverride_KeepsFullTargets(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernated)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{{Name: "db-0", Type: "rds"}, {Name: "db-1", Type: "rds"}}
	plan.Status.CurrentCycleID = "cyc-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationWakeUp
	plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
		CycleID: "cyc-1", ExceptionName: "",
		Targets:   plan.Spec.Targets,
		Execution: plan.Spec.Execution, Behavior: plan.Spec.Behavior,
	}
	exc := hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "weekend", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionAwake,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"SAT"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db-1", Disabled: true},
			},
		},
	}
	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{exc}
	ep := st.effectivePlan(plan)
	require.NotNil(t, ep)
	// Disabled targets stay listed (D1); skipping happens at transition.
	require.Len(t, ep.Spec.Targets, 2)
	assert.Equal(t, "db-0", ep.Spec.Targets[0].Name)
	assert.Equal(t, "db-1", ep.Spec.Targets[1].Name)
	assert.Equal(t, "cyc-1", plan.Status.PlanSnapshot.CycleID)
	assert.Len(t, plan.Status.PlanSnapshot.Targets, 2, "snapshot must preserve full intent")
}

func TestTransitionToWakingUp_AwakeOverride_SeedsSkippedExecutions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		excType hibernatorv1alpha1.ExceptionType
	}{
		{name: "canonical awake", excType: hibernatorv1alpha1.ExceptionAwake},
		{name: "deprecated suspend alias", excType: hibernatorv1alpha1.ExceptionSuspend},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernated)
			plan.Spec.Targets = []hibernatorv1alpha1.Target{{Name: "db-0", Type: "rds"}, {Name: "db-1", Type: "rds"}}
			plan.Status.CurrentCycleID = "cyc-1"
			plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
			plan.Status.PlanSnapshot = &hibernatorv1alpha1.PlanSnapshot{
				CycleID: "cyc-1", ExceptionName: "",
				Targets:   plan.Spec.Targets,
				Execution: plan.Spec.Execution, Behavior: plan.Spec.Behavior,
			}
			plan.Status.AppliedExceptionOverride = ""
			exc := hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "weekend", Namespace: "default"},
				Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					Type:       tc.excType,
					ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
					ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"SAT"}}},
					TargetOverrides: []hibernatorv1alpha1.TargetOverride{
						{TargetName: "db-1", Disabled: true},
					},
				},
			}
			c := newHandlerFakeClient(plan)
			st := newHandlerState(plan, c)
			st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{exc}

			h := &idleState{state: st}
			_, err := h.transitionToWakingUp(st.Log, hibernatorv1alpha1.TriggerSchedule)
			require.NoError(t, err)

			upd := <-planStatuses(st).C()
			require.NotNil(t, upd.Mutator)

			testPlan := plan.DeepCopy()
			upd.Mutator.Mutate(testPlan)

			assert.Equal(t, hibernatorv1alpha1.PhaseWakingUp, testPlan.Status.Phase)
			// Both targets listed; db-1 seeded skipped so only db-0 runs (D1).
			require.Len(t, testPlan.Status.Executions, 2)
			assert.Equal(t, "db-0", testPlan.Status.Executions[0].Target)
			assert.Equal(t, hibernatorv1alpha1.StatePending, testPlan.Status.Executions[0].State)
			assert.Equal(t, "db-1", testPlan.Status.Executions[1].Target)
			assert.Equal(t, hibernatorv1alpha1.StateSkipped, testPlan.Status.Executions[1].State)
			assert.Contains(t, testPlan.Status.Executions[1].Message, "Skipped: disabled by exception weekend")
			require.NotNil(t, testPlan.Status.PlanSnapshot, "awake wakeup must preserve hibernation snapshot")
			assert.Len(t, testPlan.Status.PlanSnapshot.Targets, 2, "snapshot must keep full intent for Monday revert")
			assert.Equal(t, "", testPlan.Status.AppliedExceptionOverride)
			assert.Equal(t, "cyc-1", testPlan.Status.CurrentCycleID)
		})
	}
}

func TestEffectivePlan_WakeUpExpiredAwake_FrozenToExecutions(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	// Base spec gained db-2 mid-cycle; frozen executions must exclude it (D3).
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db-0", Type: "rds"},
		{Name: "db-1", Type: "rds"},
		{Name: "db-2", Type: "rds"},
	}
	plan.Status.CurrentCycleID = "cyc-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationWakeUp
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{Target: "db-0", Executor: "rds", State: hibernatorv1alpha1.StatePending},
		{Target: "db-1", Executor: "rds", State: hibernatorv1alpha1.StateSkipped, Message: "Skipped: disabled by exception weekend"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = nil // awake expired/deleted mid-wakeup

	ep := st.effectivePlan(plan)
	require.NotNil(t, ep)
	require.Len(t, ep.Spec.Targets, 2, "wakeup intent frozen to executions after exception gone")
	assert.Equal(t, "db-0", ep.Spec.Targets[0].Name)
	assert.Equal(t, "db-1", ep.Spec.Targets[1].Name)
}

func TestTransitionToHibernating_AllDisabled_CompletesWithoutJobs(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db-0", Type: "rds"},
		{Name: "db-1", Type: "rds"},
		{Name: "db-2", Type: "rds"},
	}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "all-off", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(24 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db-0", Disabled: true},
				{TargetName: "db-1", Disabled: true},
				{TargetName: "db-2", Disabled: true},
			},
		},
	}

	c := newHandlerFakeClient(plan, exc)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{*exc}

	h := &idleState{state: st}
	_, err := h.transitionToHibernating(nil, st.Log, false, hibernatorv1alpha1.TriggerSchedule)
	require.NoError(t, err)

	upd := <-planStatuses(st).C()
	require.NotNil(t, upd.Mutator)

	testPlan := plan.DeepCopy()
	upd.Mutator.Mutate(testPlan)

	require.Len(t, testPlan.Status.Executions, 3)
	for _, e := range testPlan.Status.Executions {
		assert.Equal(t, hibernatorv1alpha1.StateSkipped, e.State)
		assert.Contains(t, e.Message, "Skipped: disabled by exception all-off")
	}

	// Full-target stage resolves all-terminal with zero jobs dispatched.
	status := GetStageStatus(st.Log, testPlan, scheduler.ExecutionStage{Targets: []string{"db-0", "db-1", "db-2"}})
	assert.True(t, status.AllTerminal)
	assert.False(t, status.HasPending)
	assert.Equal(t, 3, status.SkippedCount)
}

func TestCreateRunnerJob_AwakeParamOverrideSetsPartialWakeupEnv(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	plan.Status.CurrentCycleID = "cyc-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationWakeUp
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{
			Name:       "ec2-fleet",
			Type:       "ec2",
			Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"selector":{"tags":{"env":"dev"}}}`)},
		},
		{
			Name:       "db",
			Type:       "rds",
			Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"selector":{"includeAll":true}}`)},
		},
	}

	exc := hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "partial-ec2", Namespace: "default"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionAwake,
			ValidFrom:  metav1.Time{Time: time.Now().Add(-1 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(1 * time.Hour)},
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"THU"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{
					TargetName: "ec2-fleet",
					Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"selector":{"instanceIds":["i-01","i-02"]}}`)},
				},
			},
		},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	st.PlanCtx.Exceptions = []hibernatorv1alpha1.ScheduleException{exc}

	effective := st.effectivePlan(plan)
	require.NoError(t, st.createRunnerJob(context.Background(), st.Log, st.Clock, effective, &effective.Spec.Targets[0], hibernatorv1alpha1.OperationWakeUp, ExecutorInfra{}))
	require.NoError(t, st.createRunnerJob(context.Background(), st.Log, st.Clock, effective, &effective.Spec.Targets[1], hibernatorv1alpha1.OperationWakeUp, ExecutorInfra{}))
	require.NoError(t, st.createRunnerJob(context.Background(), st.Log, st.Clock, effective, &effective.Spec.Targets[0], hibernatorv1alpha1.OperationHibernate, ExecutorInfra{}))

	var jobs batchv1.JobList
	require.NoError(t, c.List(context.Background(), &jobs, client.InNamespace("default")))
	require.Len(t, jobs.Items, 3)

	envVal := func(job batchv1.Job, name string) (string, bool) {
		for _, e := range job.Spec.Template.Spec.Containers[0].Env {
			if e.Name == name {
				return e.Value, true
			}
		}
		return "", false
	}

	for _, job := range jobs.Items {
		target := job.Labels["hibernator.ardikabs.com/target"]
		op := job.Labels["hibernator.ardikabs.com/operation"]
		val, found := envVal(job, "HIBERNATOR_PARTIAL_WAKEUP")
		if target == "ec2-fleet" && op == string(hibernatorv1alpha1.OperationWakeUp) {
			assert.True(t, found, "wakeup job with awake parameter override must set HIBERNATOR_PARTIAL_WAKEUP")
			assert.Equal(t, "true", val)
		} else {
			assert.False(t, found, "target=%s op=%s must not set HIBERNATOR_PARTIAL_WAKEUP", target, op)
		}
	}
}
