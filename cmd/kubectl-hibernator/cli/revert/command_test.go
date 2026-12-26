/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package revert

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/clock"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/common"
	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/output"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func testCtx() (context.Context, *bytes.Buffer) {
	var buf bytes.Buffer
	ctx := output.WithFormatter(context.Background(), output.NewFormatter(&buf, &buf))
	return output.WithWriter(ctx, &buf), &buf
}

func useFakeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(common.Scheme).WithObjects(objs...).Build()
	prev := common.ClientFactory
	common.ClientFactory = func(*common.RootOptions) (client.Client, error) { return c, nil }
	t.Cleanup(func() { common.ClientFactory = prev })
	return c
}

func TestRunRevertRejectsIneligiblePhases(t *testing.T) {
	cases := []struct {
		name        string
		phase       hibernatorv1alpha1.PlanPhase
		annotations map[string]string
		wantContain string
	}{
		{
			name:        "Active phase",
			phase:       hibernatorv1alpha1.PhaseActive,
			wantContain: "cannot revert",
		},
		{
			name:        "Hibernated phase",
			phase:       hibernatorv1alpha1.PhaseHibernated,
			wantContain: "cannot revert",
		},
		{
			name:        "WakingUp phase explains mid-wakeup constraint",
			phase:       hibernatorv1alpha1.PhaseWakingUp,
			wantContain: "mid-wakeup revert is not supported",
		},
		{
			name:  "Suspended at Active",
			phase: hibernatorv1alpha1.PhaseSuspended,
			annotations: map[string]string{
				wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseActive),
			},
			wantContain: "not suspended mid-hibernation",
		},
		{
			name:        "Suspended without suspended-at-phase",
			phase:       hibernatorv1alpha1.PhaseSuspended,
			wantContain: "not suspended mid-hibernation",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "p",
					Namespace:   "test-ns",
					Annotations: tc.annotations,
				},
				Status: hibernatorv1alpha1.HibernatePlanStatus{Phase: tc.phase},
			}
			useFakeClient(t, plan)
			ctx, _ := testCtx()

			require.ErrorContains(t, runRevert(ctx, &revertOptions{root: &common.RootOptions{Namespace: "test-ns"}}, "p"), tc.wantContain)
		})
	}
}

func TestRunRevertSetsAnnotationOnHibernatingPlan(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "test-ns"},
		Status:     hibernatorv1alpha1.HibernatePlanStatus{Phase: hibernatorv1alpha1.PhaseHibernating},
	}
	c := useFakeClient(t, plan)
	ctx, buf := testCtx()

	require.NoError(t, runRevert(ctx, &revertOptions{root: &common.RootOptions{Namespace: "test-ns"}}, "p"))

	var got hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "test-ns", Name: "p"}, &got))
	require.Equal(t, "true", got.Annotations[wellknown.AnnotationRevert])
	require.Contains(t, buf.String(), "drain")
}

func TestRunRevertSetsAnnotationOnSuspendedMidHibernationPlan(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "p",
			Namespace: "test-ns",
			Annotations: map[string]string{
				wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseHibernating),
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{Phase: hibernatorv1alpha1.PhaseSuspended},
	}
	c := useFakeClient(t, plan)
	ctx, buf := testCtx()

	require.NoError(t, runRevert(ctx, &revertOptions{root: &common.RootOptions{Namespace: "test-ns"}}, "p"))

	var got hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "test-ns", Name: "p"}, &got))
	require.Equal(t, "true", got.Annotations[wellknown.AnnotationRevert])
	require.Contains(t, buf.String(), "Suspension will be cleared")
}

func TestRunRevertDryRunHibernatingReportsDrainingTargets(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "test-ns"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Targets: []hibernatorv1alpha1.Target{
				{Name: "db", Type: "rds"},
				{Name: "cache", Type: "ec2"},
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase: hibernatorv1alpha1.PhaseHibernating,
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "db", Executor: "rds", State: hibernatorv1alpha1.StateRunning, LogsRef: "exec-db"},
				{Target: "cache", Executor: "ec2", State: hibernatorv1alpha1.StatePending},
			},
		},
	}
	useFakeClient(t, plan)
	ctx, buf := testCtx()

	require.NoError(t, runRevert(ctx, &revertOptions{root: &common.RootOptions{Namespace: "test-ns"}, dryRun: true}, "p"))
	require.Contains(t, buf.String(), "RUNNING")
	require.Contains(t, buf.String(), "1 target(s) draining")
}

func TestRunRevertEmptyPhaseMessage(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "test-ns"},
	}
	useFakeClient(t, plan)
	ctx, _ := testCtx()

	require.ErrorContains(t, runRevert(ctx, &revertOptions{root: &common.RootOptions{Namespace: "test-ns"}}, "p"), "no recorded phase yet")
}

func TestRunRevertSetsAnnotationOnErrorPlan(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "test-ns"},
		Status:     hibernatorv1alpha1.HibernatePlanStatus{Phase: hibernatorv1alpha1.PhaseError},
	}
	c := useFakeClient(t, plan)
	ctx, _ := testCtx()

	// No --wait: only the annotation is asserted, the controller does the rest.
	require.NoError(t, runRevert(ctx, &revertOptions{root: &common.RootOptions{Namespace: "test-ns"}}, "p"))

	var got hibernatorv1alpha1.HibernatePlan
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "test-ns", Name: "p"}, &got))
	require.Equal(t, "true", got.Annotations[wellknown.AnnotationRevert])
}

func TestRunRevertDryRunReportsTargets(t *testing.T) {
	// No restore ConfigMap seeded: every target reports NO DATA and the
	// command still succeeds with a no-op warning.
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "test-ns"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Targets: []hibernatorv1alpha1.Target{{Name: "db", Type: "rds"}},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{Phase: hibernatorv1alpha1.PhaseError},
	}
	useFakeClient(t, plan)
	ctx, buf := testCtx()

	require.NoError(t, runRevert(ctx, &revertOptions{root: &common.RootOptions{Namespace: "test-ns"}, dryRun: true}, "p"))
	require.Contains(t, buf.String(), "NO DATA")
	require.Contains(t, buf.String(), "0 target(s) will be reverted")
}

func TestRunRevertPrintsSuspendedGuidanceDuringOffHours(t *testing.T) {
	prev := clockFactory
	// Monday 20:15 UTC — inside off-hours 20:00–07:00.
	clockFactory = func() clock.Clock {
		return clocktesting.NewFakeClock(time.Date(2026, 2, 9, 20, 15, 0, 0, time.UTC))
	}
	t.Cleanup(func() { clockFactory = prev })

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "test-ns"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{
					{Start: "20:00", End: "07:00", DaysOfWeek: []string{"MON", "TUE"}},
				},
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{Phase: hibernatorv1alpha1.PhaseHibernating},
	}
	useFakeClient(t, plan)
	ctx, buf := testCtx()

	require.NoError(t, runRevert(ctx, &revertOptions{root: &common.RootOptions{Namespace: "test-ns"}}, "p"))
	out := buf.String()
	require.Contains(t, out, "Expected phase after revert: Suspended until 2026-02-10T07:00:00Z")
	require.Contains(t, out, "Adjust suspend-until")
	require.Contains(t, out, "ScheduleException (type awake)")
	require.Contains(t, out, "kubectl hibernator resume p -n test-ns")
}

func TestRunRevertPrintsActiveGuidanceDuringOnHours(t *testing.T) {
	prev := clockFactory
	// Monday 10:00 UTC — outside off-hours 20:00–07:00.
	clockFactory = func() clock.Clock {
		return clocktesting.NewFakeClock(time.Date(2026, 2, 9, 10, 0, 0, 0, time.UTC))
	}
	t.Cleanup(func() { clockFactory = prev })

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "test-ns"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{
					{Start: "20:00", End: "07:00", DaysOfWeek: []string{"MON", "TUE"}},
				},
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{Phase: hibernatorv1alpha1.PhaseError},
	}
	useFakeClient(t, plan)
	ctx, buf := testCtx()

	require.NoError(t, runRevert(ctx, &revertOptions{root: &common.RootOptions{Namespace: "test-ns"}}, "p"))
	out := buf.String()
	require.Contains(t, out, "Expected phase after revert: Active")
	require.NotContains(t, out, "Adjust suspend-until")
}
