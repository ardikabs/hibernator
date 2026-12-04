/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/message"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// newPatchRecordingClient is newHandlerFakeClient that also records the body of every
// patch sent to the API server, so a test can assert which fields a handler writes.
func newPatchRecordingClient(patches *[]string, objs ...client.Object) client.Client {
	return fake.NewClientBuilder().
		WithScheme(newHandlerScheme()).
		WithObjects(objs...).
		WithStatusSubresource(&hibernatorv1alpha1.HibernatePlan{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				data, err := patch.Data(obj)
				if err != nil {
					return err
				}
				*patches = append(*patches, string(data))
				return c.Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()
}

func annotationSuspendedPlan(until string) *hibernatorv1alpha1.HibernatePlan {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseSuspended)
	plan.Annotations = map[string]string{
		wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseActive),
		wellknown.AnnotationSuspendReason:    "maintenance",
	}
	if until != "" {
		plan.Annotations[wellknown.AnnotationSuspendUntil] = until
	}
	return plan
}

func TestSuspendedState_AnnotationOnly_DeadlinePending_StaysSuspended(t *testing.T) {
	clk := clocktesting.NewFakeClock(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	plan := annotationSuspendedPlan(clk.Now().Add(2 * time.Hour).Format(time.RFC3339))
	var patches []string
	c := newPatchRecordingClient(&patches, plan)
	st := newHandlerState(plan, c)
	st.Clock = clk

	result, err := (&suspendedState{state: st}).Handle(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 2*time.Hour, result.DeadlineAfter)
	assert.False(t, result.Requeue)
	assert.Zero(t, planStatuses(st).Len(), "still suspended: no phase change")
	assert.Empty(t, patches)
}

func TestSuspendedState_AnnotationOnly_DeadlineExpired_RemovesAnnotationsWithoutTouchingSpec(t *testing.T) {
	clk := clocktesting.NewFakeClock(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	plan := annotationSuspendedPlan(clk.Now().Add(-time.Minute).Format(time.RFC3339))
	var patches []string
	c := newPatchRecordingClient(&patches, plan)
	st := newHandlerState(plan, c)
	st.Clock = clk

	result, err := (&suspendedState{state: st}).Handle(context.Background())
	require.NoError(t, err)

	assert.True(t, result.Requeue)
	assert.Equal(t, hibernatorv1alpha1.PhaseActive, plan.Status.Phase)
	assertAnnotationResume(t, c, plan, patches)
}

func TestSuspendedState_AnnotationOnly_OnDeadline_RevokesWithoutTouchingSpecOrResuming(t *testing.T) {
	clk := clocktesting.NewFakeClock(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	plan := annotationSuspendedPlan(clk.Now().Format(time.RFC3339))
	var patches []string
	c := newPatchRecordingClient(&patches, plan)
	st := newHandlerState(plan, c)
	st.Clock = clk

	result, err := (&suspendedState{state: st}).OnDeadline(context.Background())
	require.NoError(t, err)

	// The resume is left to the reconcile the revocation triggers, which carries a fresh
	// schedule evaluation, so nothing is requeued on the stale cached PlanCtx here.
	assert.False(t, result.Requeue)
	assert.Zero(t, planStatuses(st).Len(), "no phase change until the fresh reconcile resumes")
	require.NotEmpty(t, patches)
	for _, p := range patches {
		assert.NotContains(t, p, `"spec"`, "annotation-only revocation must not patch spec")
	}
	var live hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(plan), &live))
	assert.False(t, live.Spec.Suspend)
	assert.NotContains(t, live.Annotations, wellknown.AnnotationSuspendUntil)
	// resume() reads these to route, then cleans them up.
	assert.Contains(t, live.Annotations, wellknown.AnnotationSuspendedAtPhase)
	assert.Contains(t, live.Annotations, wellknown.AnnotationSuspendReason)
}

func TestSuspendedState_OnDeadline_DeadlineMovedLater_KeepsSuspension(t *testing.T) {
	// The deadline was extended after the timer was armed: the stale timer must not resume.
	clk := clocktesting.NewFakeClock(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	plan := annotationSuspendedPlan(clk.Now().Add(30 * time.Minute).Format(time.RFC3339))
	var patches []string
	c := newPatchRecordingClient(&patches, plan)
	st := newHandlerState(plan, c)
	st.Clock = clk

	result, err := (&suspendedState{state: st}).OnDeadline(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 30*time.Minute, result.DeadlineAfter)
	assert.Empty(t, patches)
	assert.Zero(t, planStatuses(st).Len())
}

func TestSuspendedState_UnparseableDeadline_AnnotationOnly_Resumes(t *testing.T) {
	// An unparseable suspend-until is ignored (as suspensionGate does) instead of holding
	// the plan suspended forever or failing every reconcile.
	plan := annotationSuspendedPlan("next tuesday")
	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	result, err := (&suspendedState{state: st}).Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue)
	assert.Equal(t, hibernatorv1alpha1.PhaseActive, plan.Status.Phase)
}

func TestSuspendedState_UnparseableDeadline_SpecSuspend_StaysSuspended(t *testing.T) {
	plan := annotationSuspendedPlan("next tuesday")
	plan.Spec.Suspend = true
	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	result, err := (&suspendedState{state: st}).Handle(context.Background())
	require.NoError(t, err)
	assert.Zero(t, result.DeadlineAfter)
	assert.False(t, result.Requeue)
	assert.Zero(t, planStatuses(st).Len())
	assert.True(t, plan.Spec.Suspend)
}

func TestSuspendedState_SpecSuspend_DeadlineExpired_StillClearsSpec(t *testing.T) {
	// Unchanged behaviour for the spec form: the deadline revokes spec.suspend too.
	clk := clocktesting.NewFakeClock(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	plan := annotationSuspendedPlan(clk.Now().Add(-time.Minute).Format(time.RFC3339))
	plan.Spec.Suspend = true
	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	st.Clock = clk

	_, err := (&suspendedState{state: st}).Handle(context.Background())
	require.NoError(t, err)

	var live hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(plan), &live))
	assert.False(t, live.Spec.Suspend)
	assert.NotContains(t, live.Annotations, wellknown.AnnotationSuspendUntil)
}

func TestSelectHandler_AnnotationOnlySuspension_FullCycle(t *testing.T) {
	// Active + future suspend-until → preSuspension → Suspended with spec untouched.
	clk := clocktesting.NewFakeClock(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseActive)
	plan.Annotations = map[string]string{
		wellknown.AnnotationSuspendUntil: clk.Now().Add(time.Hour).Format(time.RFC3339),
	}
	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	st.Clock = clk

	h, ok := selectHandler(st).(*preSuspensionState)
	require.True(t, ok)
	_, err := h.Handle(context.Background())
	require.NoError(t, err)

	assert.Equal(t, hibernatorv1alpha1.PhaseSuspended, plan.Status.Phase)
	assert.False(t, plan.Spec.Suspend)
}

func assertAnnotationResume(t *testing.T, c client.Client, plan *hibernatorv1alpha1.HibernatePlan, patches []string) {
	t.Helper()
	require.NotEmpty(t, patches)
	for _, p := range patches {
		assert.NotContains(t, p, `"spec"`, "annotation-only resume must not patch spec")
	}
	var live hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(plan), &live))
	assert.False(t, live.Spec.Suspend)
	assert.NotContains(t, live.Annotations, wellknown.AnnotationSuspendUntil)
	assert.NotContains(t, live.Annotations, wellknown.AnnotationSuspendReason)
	assert.NotContains(t, live.Annotations, wellknown.AnnotationSuspendedAtPhase)
}

// A deadline timer fires on the worker's cached PlanCtx, whose schedule result predates the
// deadline. The cached result must never drive the resume: OnDeadline revokes only, and the
// fresh reconcile it triggers resumes on a current evaluation.

func TestSuspendedState_OnDeadline_StaleSchedule_DoesNotResumeIntoHibernating(t *testing.T) {
	// Revert during the hibernation window: suspend-until is the window end, and the cached
	// result still says ShouldHibernate=true.
	clk := clocktesting.NewFakeClock(time.Date(2026, 2, 10, 6, 1, 10, 0, time.UTC))
	plan := annotationSuspendedPlan(clk.Now().Format(time.RFC3339))
	var patches []string
	c := newPatchRecordingClient(&patches, plan)
	st := newHandlerState(plan, c)
	st.Clock = clk
	st.PlanCtx.Schedule = &message.ScheduleEvaluation{ShouldHibernate: true} // stale

	result, err := (&suspendedState{state: st}).OnDeadline(context.Background())
	require.NoError(t, err)
	assert.False(t, result.Requeue, "requeue would hand the stale result to idleState")
	assert.Equal(t, hibernatorv1alpha1.PhaseSuspended, plan.Status.Phase)

	// The reconcile triggered by the revocation delivers a fresh evaluation.
	st.PlanCtx.Schedule = &message.ScheduleEvaluation{ShouldHibernate: false}
	result, err = (&suspendedState{state: st}).Handle(context.Background())
	require.NoError(t, err)

	assert.True(t, result.Requeue)
	assert.Equal(t, hibernatorv1alpha1.PhaseActive, plan.Status.Phase)
	assert.NotContains(t, plan.Annotations, wellknown.AnnotationSuspendedAtPhase)
	assert.NotContains(t, plan.Annotations, wellknown.AnnotationSuspendReason)
}

func TestSuspendedState_OnDeadline_StaleSchedule_DoesNotRouteMidExecutionResume(t *testing.T) {
	// Suspended mid-shutdown. The stale result says still off-hours, which would resume the
	// in-flight shutdown; the fresh one says on-hours, so the shutdown is abandoned.
	clk := clocktesting.NewFakeClock(time.Date(2026, 2, 10, 6, 1, 10, 0, time.UTC))
	plan := annotationSuspendedPlan(clk.Now().Format(time.RFC3339))
	plan.Annotations[wellknown.AnnotationSuspendedAtPhase] = string(hibernatorv1alpha1.PhaseHibernating)
	var patches []string
	c := newPatchRecordingClient(&patches, plan)
	st := newHandlerState(plan, c)
	st.Clock = clk
	st.PlanCtx.Schedule = &message.ScheduleEvaluation{ShouldHibernate: true} // stale

	result, err := (&suspendedState{state: st}).OnDeadline(context.Background())
	require.NoError(t, err)
	assert.False(t, result.Requeue)
	assert.Equal(t, hibernatorv1alpha1.PhaseSuspended, plan.Status.Phase, "stale result must not route the resume")

	st.PlanCtx.Schedule = &message.ScheduleEvaluation{ShouldHibernate: false}
	_, err = (&suspendedState{state: st}).Handle(context.Background())
	require.NoError(t, err)

	assert.Equal(t, hibernatorv1alpha1.PhaseActive, plan.Status.Phase)
}

func TestSuspendedState_OnDeadline_StaleSchedule_DoesNotForceWakeUp(t *testing.T) {
	// Suspended while Hibernated with restore data. A stale ShouldHibernate=false would force
	// a wake-up; the fresh result says still off-hours, so the plan must not wake.
	clk := clocktesting.NewFakeClock(time.Date(2026, 2, 9, 22, 0, 0, 0, time.UTC))
	plan := annotationSuspendedPlan(clk.Now().Format(time.RFC3339))
	plan.Annotations[wellknown.AnnotationSuspendedAtPhase] = string(hibernatorv1alpha1.PhaseHibernated)
	var patches []string
	c := newPatchRecordingClient(&patches, plan)
	st := newHandlerState(plan, c)
	st.Clock = clk
	st.PlanCtx.HasRestoreData = true
	st.PlanCtx.Schedule = &message.ScheduleEvaluation{ShouldHibernate: false} // stale

	result, err := (&suspendedState{state: st}).OnDeadline(context.Background())
	require.NoError(t, err)
	assert.False(t, result.Requeue)
	assert.Equal(t, hibernatorv1alpha1.PhaseSuspended, plan.Status.Phase)

	st.PlanCtx.Schedule = &message.ScheduleEvaluation{ShouldHibernate: true}
	_, err = (&suspendedState{state: st}).Handle(context.Background())
	require.NoError(t, err)

	assert.NotEqual(t, hibernatorv1alpha1.PhaseHibernated, plan.Status.Phase, "no forced wake-up path taken")
	assert.NotEqual(t, hibernatorv1alpha1.PhaseWakingUp, plan.Status.Phase)
}
