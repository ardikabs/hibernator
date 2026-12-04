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

func TestSuspendedState_AnnotationOnly_OnDeadline_RemovesAnnotationsWithoutTouchingSpec(t *testing.T) {
	clk := clocktesting.NewFakeClock(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	plan := annotationSuspendedPlan(clk.Now().Format(time.RFC3339))
	var patches []string
	c := newPatchRecordingClient(&patches, plan)
	st := newHandlerState(plan, c)
	st.Clock = clk

	result, err := (&suspendedState{state: st}).OnDeadline(context.Background())
	require.NoError(t, err)

	assert.True(t, result.Requeue)
	assertAnnotationResume(t, c, plan, patches)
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
