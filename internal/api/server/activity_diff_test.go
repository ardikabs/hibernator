/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func TestDiffPlanLifecycleEvents(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	makePlan := func(phase hibernatorv1alpha1.PlanPhase, rv string) *hibernatorv1alpha1.HibernatePlan {
		return &hibernatorv1alpha1.HibernatePlan{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:       "team-a",
				Name:            "staging-app",
				UID:             types.UID("uid-plan-1"),
				ResourceVersion: rv,
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{
				Phase: phase,
			},
		}
	}

	t.Run("created and deleted use UID in dedupeKey", func(t *testing.T) {
		p := makePlan(hibernatorv1alpha1.PhaseActive, "1")
		created := buildPlanCreatedActivity(p, "github:alice", now)
		assert.Equal(t, v1.ActivityCategoryPlan, created.event.Category)
		assert.Equal(t, v1.ActivityEventKindPlanCreated, created.event.Kind)
		assert.Equal(t, v1.ActivitySeverityInfo, created.event.Severity)
		assert.Equal(t, v1.FleetStreamResourceKindHibernatePlan, created.event.ResourceKind)
		assert.Equal(t, "Plan staging-app created", created.event.Title)
		assert.Equal(t, "github:alice", ptr.Deref(created.event.Actor, ""))
		assert.Equal(t, "plan.created|HibernatePlan|team-a/staging-app|uid-plan-1", created.dedupeKey)

		deleted := buildPlanDeletedActivity(p, "", now)
		assert.Equal(t, v1.ActivityEventKindPlanDeleted, deleted.event.Kind)
		assert.Equal(t, v1.ActivitySeverityInfo, deleted.event.Severity)
		assert.Equal(t, "Plan staging-app deleted", deleted.event.Title)
		assert.Nil(t, deleted.event.Actor)
		assert.Equal(t, "plan.deleted|HibernatePlan|team-a/staging-app|uid-plan-1", deleted.dedupeKey)
	})

	t.Run("phase transitions match spec severity matrix", func(t *testing.T) {
		cases := []struct {
			name         string
			oldPhase     hibernatorv1alpha1.PlanPhase
			newPhase     hibernatorv1alpha1.PlanPhase
			errMsg       string
			trigger      hibernatorv1alpha1.OperationTrigger
			op           hibernatorv1alpha1.PlanOperation
			wantKind     v1.ActivityEventKind
			wantSeverity v1.ActivitySeverity
			wantTitle    string
			wantDetail   string
		}{
			{
				name:         "transition into Error emits plan.failed error",
				oldPhase:     hibernatorv1alpha1.PhaseHibernating,
				newPhase:     hibernatorv1alpha1.PhaseError,
				errMsg:       "RDS timeout",
				op:           hibernatorv1alpha1.OperationHibernate,
				wantKind:     v1.ActivityEventKindPlanFailed,
				wantSeverity: v1.ActivitySeverityError,
				wantTitle:    "staging-app entered Error",
				wantDetail:   "RDS timeout",
			},
			{
				name:         "transition out of Error emits plan.recovered success",
				oldPhase:     hibernatorv1alpha1.PhaseError,
				newPhase:     hibernatorv1alpha1.PhaseActive,
				trigger:      hibernatorv1alpha1.TriggerRevert,
				wantKind:     v1.ActivityEventKindPlanRecovered,
				wantSeverity: v1.ActivitySeveritySuccess,
				wantTitle:    "staging-app recovered to Active",
				wantDetail:   "Trigger: Revert",
			},
			{
				name:         "Error to Hibernating emits plan.recovered not phase_changed",
				oldPhase:     hibernatorv1alpha1.PhaseError,
				newPhase:     hibernatorv1alpha1.PhaseHibernating,
				trigger:      hibernatorv1alpha1.TriggerRetry,
				wantKind:     v1.ActivityEventKindPlanRecovered,
				wantSeverity: v1.ActivitySeveritySuccess,
				wantTitle:    "staging-app recovered to Hibernating",
				wantDetail:   "Trigger: Retry",
			},
			{
				name:         "Hibernating to Hibernated emits success",
				oldPhase:     hibernatorv1alpha1.PhaseHibernating,
				newPhase:     hibernatorv1alpha1.PhaseHibernated,
				trigger:      hibernatorv1alpha1.TriggerSchedule,
				wantKind:     v1.ActivityEventKindPlanPhaseChanged,
				wantSeverity: v1.ActivitySeveritySuccess,
				wantTitle:    "staging-app is now Hibernated",
				wantDetail:   "Trigger: Schedule",
			},
			{
				name:         "WakingUp to Active emits success",
				oldPhase:     hibernatorv1alpha1.PhaseWakingUp,
				newPhase:     hibernatorv1alpha1.PhaseActive,
				trigger:      hibernatorv1alpha1.TriggerSchedule,
				wantKind:     v1.ActivityEventKindPlanPhaseChanged,
				wantSeverity: v1.ActivitySeveritySuccess,
				wantTitle:    "staging-app is now Active",
				wantDetail:   "Trigger: Schedule",
			},
			{
				name:         "Active to Hibernating emits info",
				oldPhase:     hibernatorv1alpha1.PhaseActive,
				newPhase:     hibernatorv1alpha1.PhaseHibernating,
				trigger:      hibernatorv1alpha1.TriggerOverride,
				wantKind:     v1.ActivityEventKindPlanPhaseChanged,
				wantSeverity: v1.ActivitySeverityInfo,
				wantTitle:    "staging-app started Hibernating",
				wantDetail:   "Trigger: Override",
			},
			{
				name:         "Hibernated to WakingUp emits info",
				oldPhase:     hibernatorv1alpha1.PhaseHibernated,
				newPhase:     hibernatorv1alpha1.PhaseWakingUp,
				trigger:      hibernatorv1alpha1.TriggerSchedule,
				wantKind:     v1.ActivityEventKindPlanPhaseChanged,
				wantSeverity: v1.ActivitySeverityInfo,
				wantTitle:    "staging-app started WakingUp",
				wantDetail:   "Trigger: Schedule",
			},
			{
				name:         "Active to Suspended emits info",
				oldPhase:     hibernatorv1alpha1.PhaseActive,
				newPhase:     hibernatorv1alpha1.PhaseSuspended,
				wantKind:     v1.ActivityEventKindPlanPhaseChanged,
				wantSeverity: v1.ActivitySeverityInfo,
				wantTitle:    "staging-app suspended",
			},
			{
				name:         "Error to Suspended emits plan.phase_changed info not plan.recovered",
				oldPhase:     hibernatorv1alpha1.PhaseError,
				newPhase:     hibernatorv1alpha1.PhaseSuspended,
				wantKind:     v1.ActivityEventKindPlanPhaseChanged,
				wantSeverity: v1.ActivitySeverityInfo,
				wantTitle:    "staging-app suspended",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				oldP := makePlan(tc.oldPhase, "10")
				newP := makePlan(tc.newPhase, "11")
				newP.Status.ErrorMessage = tc.errMsg
				newP.Status.OperationTrigger = tc.trigger
				newP.Status.CurrentOperation = tc.op

				cands := diffPlanUpdate(oldP, newP, now)
				require.Len(t, cands, 1)
				ev := cands[0].event
				assert.Equal(t, tc.wantKind, ev.Kind)
				assert.Equal(t, tc.wantSeverity, ev.Severity)
				assert.Equal(t, tc.wantTitle, ev.Title)
				assert.Equal(t, tc.wantDetail, ptr.Deref(ev.Detail, ""))
				assert.Equal(t, v1.PlanPhase(tc.newPhase), ptr.Deref(ev.Phase, ""))
				assert.Equal(t, v1.PlanPhase(tc.oldPhase), ptr.Deref(ev.PreviousPhase, ""))
				assert.Equal(t, string(tc.wantKind)+"|HibernatePlan|team-a/staging-app|11", cands[0].dedupeKey)
			})
		}
	})

	t.Run("control annotations and spec.suspend emit plan.action", func(t *testing.T) {
		cases := []struct {
			name        string
			mutateOld   func(*hibernatorv1alpha1.HibernatePlan)
			mutateNew   func(*hibernatorv1alpha1.HibernatePlan)
			wantTrigger string
		}{
			{
				name:        "spec.suspend true",
				mutateNew:   func(p *hibernatorv1alpha1.HibernatePlan) { p.Spec.Suspend = true },
				wantTrigger: string(v1.PlanActionSuspend),
			},
			{
				name:        "spec.suspend false",
				mutateOld:   func(p *hibernatorv1alpha1.HibernatePlan) { p.Spec.Suspend = true },
				wantTrigger: string(v1.PlanActionResume),
			},
			{
				name: "suspend-until added",
				mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
					p.Annotations = map[string]string{
						wellknown.AnnotationSuspendUntil:  "2026-12-31T00:00:00Z",
						wellknown.AnnotationSuspendReason: "maintenance",
					}
				},
				wantTrigger: string(v1.PlanActionSuspend),
			},
			{
				name: "spec.suspend false with non-expired suspend-until emits resume",
				mutateOld: func(p *hibernatorv1alpha1.HibernatePlan) {
					p.Spec.Suspend = true
					p.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: "2026-12-31T00:00:00Z"}
				},
				wantTrigger: string(v1.PlanActionResume),
			},
			{
				name: "suspend-until removed before expiry emits resume",
				mutateOld: func(p *hibernatorv1alpha1.HibernatePlan) {
					p.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: "2026-12-31T00:00:00Z"}
				},
				wantTrigger: string(v1.PlanActionResume),
			},
			{
				name: "override activated",
				mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
					p.Annotations = map[string]string{
						wellknown.AnnotationOverrideAction:      "true",
						wellknown.AnnotationOverridePhaseTarget: "wakeup",
					}
				},
				wantTrigger: string(v1.PlanActionOverride),
			},
			{
				name: "override cancelled manually before override-until expiry",
				mutateOld: func(p *hibernatorv1alpha1.HibernatePlan) {
					p.Annotations = map[string]string{
						wellknown.AnnotationOverrideAction: "true",
						wellknown.AnnotationOverrideUntil:  "2026-12-31T00:00:00Z",
					}
				},
				wantTrigger: string(v1.PlanActionCancelOverride),
			},
			{
				name: "restart applied",
				mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
					p.Annotations = map[string]string{wellknown.AnnotationRestart: "true"}
				},
				wantTrigger: string(v1.PlanActionRestart),
			},
			{
				name: "retry-now applied",
				mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
					p.Annotations = map[string]string{wellknown.AnnotationRetryNow: "true"}
				},
				wantTrigger: string(v1.PlanActionRetry),
			},
			{
				name: "revert applied",
				mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
					p.Annotations = map[string]string{wellknown.AnnotationRevert: "true"}
				},
				wantTrigger: string(v1.PlanActionRevert),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				oldP := makePlan(hibernatorv1alpha1.PhaseActive, "20")
				newP := makePlan(hibernatorv1alpha1.PhaseActive, "21")
				if tc.mutateOld != nil {
					tc.mutateOld(oldP)
				}
				if tc.mutateNew != nil {
					tc.mutateNew(newP)
				}
				cands := diffPlanUpdate(oldP, newP, now)
				require.Len(t, cands, 1)
				assert.Equal(t, v1.ActivityEventKindPlanAction, cands[0].event.Kind)
				assert.Equal(t, v1.ActivitySeverityInfo, cands[0].event.Severity)
				assert.Equal(t, tc.wantTrigger, ptr.Deref(cands[0].event.Trigger, ""))
				assert.Equal(t, "plan.action|HibernatePlan|team-a/staging-app|21", cands[0].dedupeKey)
			})
		}
	})

	t.Run("noise exclusions emit zero events", func(t *testing.T) {
		// Same-phase execution progress tick
		oldP := makePlan(hibernatorv1alpha1.PhaseHibernating, "30")
		newP := makePlan(hibernatorv1alpha1.PhaseHibernating, "31")
		newP.Status.CurrentStageIndex = 2
		newP.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{Target: "rds", State: hibernatorv1alpha1.StateRunning}}
		assert.Empty(t, diffPlanUpdate(oldP, newP, now))

		// RetryCount bump while staying in Error
		errOld := makePlan(hibernatorv1alpha1.PhaseError, "32")
		errNew := makePlan(hibernatorv1alpha1.PhaseError, "33")
		errNew.Status.RetryCount = 2
		assert.Empty(t, diffPlanUpdate(errOld, errNew, now))

		// Routine spec edit (schedule/labels)
		specOld := makePlan(hibernatorv1alpha1.PhaseActive, "34")
		specNew := makePlan(hibernatorv1alpha1.PhaseActive, "35")
		specNew.Labels = map[string]string{"env": "staging"}
		specNew.Spec.Schedule.Timezone = "Asia/Jakarta"
		assert.Empty(t, diffPlanUpdate(specOld, specNew, now))

		// Controller consuming one-shot annotations
		for _, key := range []string{wellknown.AnnotationRestart, wellknown.AnnotationRetryNow, wellknown.AnnotationRevert} {
			o := makePlan(hibernatorv1alpha1.PhaseActive, "36")
			o.Annotations = map[string]string{key: "true"}
			n := makePlan(hibernatorv1alpha1.PhaseActive, "37")
			assert.Empty(t, diffPlanUpdate(o, n, now), "consuming %s must not emit plan.action", key)
		}

		// Controller auto-suspend during revert consumption (annotation-only and spec.suspend)
		revOld := makePlan(hibernatorv1alpha1.PhaseWakingUp, "38")
		revOld.Annotations = map[string]string{wellknown.AnnotationRevert: "true"}
		revNew := makePlan(hibernatorv1alpha1.PhaseWakingUp, "39")
		revNew.Annotations = map[string]string{
			wellknown.AnnotationSuspendUntil:  "2026-12-31T06:00:00Z",
			wellknown.AnnotationSuspendReason: "revert",
		}
		assert.Empty(t, diffPlanUpdate(revOld, revNew, now))

		revSpecOld := makePlan(hibernatorv1alpha1.PhaseWakingUp, "38a")
		revSpecOld.Annotations = map[string]string{wellknown.AnnotationRevert: "true"}
		revSpecNew := makePlan(hibernatorv1alpha1.PhaseWakingUp, "39a")
		revSpecNew.Spec.Suspend = true
		revSpecNew.Annotations = map[string]string{
			wellknown.AnnotationSuspendUntil:  "2026-12-31T06:00:00Z",
			wellknown.AnnotationSuspendReason: "revert",
		}
		assert.Empty(t, diffPlanUpdate(revSpecOld, revSpecNew, now), "controller revert auto-suspend via spec.suspend must not emit plan.action")

		// Controller clearing spec.suspend on expired suspend-until
		expSpecOld := makePlan(hibernatorv1alpha1.PhaseSuspended, "40a")
		expSpecOld.Spec.Suspend = true
		expSpecOld.Annotations = map[string]string{
			wellknown.AnnotationSuspendUntil: now.Add(-time.Minute).Format(time.RFC3339),
		}
		expSpecNew := makePlan(hibernatorv1alpha1.PhaseSuspended, "41a")
		assert.Empty(t, diffPlanUpdate(expSpecOld, expSpecNew, now), "controller clearing spec.suspend on expiry must not emit plan.action")

		// Controller clearing spec.suspend on revert from Suspended
		revResumeSpecOld := makePlan(hibernatorv1alpha1.PhaseSuspended, "40b")
		revResumeSpecOld.Spec.Suspend = true
		revResumeSpecOld.Annotations = map[string]string{
			wellknown.AnnotationRevert:       "true",
			wellknown.AnnotationSuspendUntil: now.Add(time.Hour).Format(time.RFC3339),
		}
		revResumeSpecNew := makePlan(hibernatorv1alpha1.PhaseSuspended, "41b")
		assert.Empty(t, diffPlanUpdate(revResumeSpecOld, revResumeSpecNew, now), "controller clearing spec.suspend on revert from Suspended must not emit plan.action")

		// Controller removing expired suspend-until annotation
		expAnnOld := makePlan(hibernatorv1alpha1.PhaseSuspended, "42a")
		expAnnOld.Annotations = map[string]string{
			wellknown.AnnotationSuspendUntil: now.Format(time.RFC3339),
		}
		expAnnNew := makePlan(hibernatorv1alpha1.PhaseSuspended, "43a")
		assert.Empty(t, diffPlanUpdate(expAnnOld, expAnnNew, now), "controller removing expired suspend-until must not emit plan.action")

		// Controller removing suspend-until on revert from Suspended
		revAnnOld := makePlan(hibernatorv1alpha1.PhaseSuspended, "42b")
		revAnnOld.Annotations = map[string]string{
			wellknown.AnnotationSuspendUntil: now.Add(time.Hour).Format(time.RFC3339),
			wellknown.AnnotationRevert:       "true",
		}
		revAnnNew := makePlan(hibernatorv1alpha1.PhaseSuspended, "43b")
		assert.Empty(t, diffPlanUpdate(revAnnOld, revAnnNew, now), "controller removing suspend-until on revert from Suspended must not emit plan.action")

		// Controller clearing override when entering suspension (suspended-at-phase newly added)
		ovrSuspOld := makePlan(hibernatorv1alpha1.PhaseActive, "44a")
		ovrSuspOld.Annotations = map[string]string{
			wellknown.AnnotationOverrideAction: "true",
		}
		ovrSuspNew := makePlan(hibernatorv1alpha1.PhaseActive, "45a")
		ovrSuspNew.Annotations = map[string]string{
			wellknown.AnnotationSuspendedAtPhase: string(hibernatorv1alpha1.PhaseActive),
		}
		assert.Empty(t, diffPlanUpdate(ovrSuspOld, ovrSuspNew, now), "controller clearing override on suspension must not emit plan.action")

		// Controller clearing override when override-until expired
		ovrExpOld := makePlan(hibernatorv1alpha1.PhaseActive, "44b")
		ovrExpOld.Annotations = map[string]string{
			wellknown.AnnotationOverrideAction: "true",
			wellknown.AnnotationOverrideUntil:  now.Add(-time.Second).Format(time.RFC3339),
		}
		ovrExpNew := makePlan(hibernatorv1alpha1.PhaseActive, "45b")
		assert.Empty(t, diffPlanUpdate(ovrExpOld, ovrExpNew, now), "controller clearing expired override must not emit plan.action")

		// Initial reconciliation Pending -> Active
		assert.Empty(t, diffPlanUpdate(makePlan("", "40"), makePlan(hibernatorv1alpha1.PhasePending, "41"), now))
		assert.Empty(t, diffPlanUpdate(makePlan(hibernatorv1alpha1.PhasePending, "41"), makePlan(hibernatorv1alpha1.PhaseActive, "42"), now))
	})
}

func TestDiffExceptionEvents(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	makeExc := func(state hibernatorv1alpha1.ExceptionState, rv string) *hibernatorv1alpha1.ScheduleException {
		return &hibernatorv1alpha1.ScheduleException{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:       "team-a",
				Name:            "release-freeze",
				UID:             types.UID("uid-exc-1"),
				ResourceVersion: rv,
			},
			Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
				Type:    hibernatorv1alpha1.ExceptionAwake,
				PlanRef: hibernatorv1alpha1.PlanReference{Name: "staging-app"},
			},
			Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: state},
		}
	}

	created := buildExceptionCreatedActivity(makeExc("", "1"), "github:bob", now)
	assert.Equal(t, v1.ActivityEventKindExceptionCreated, created.event.Kind)
	assert.Equal(t, "Exception release-freeze created", created.event.Title)
	assert.Equal(t, "awake for staging-app", ptr.Deref(created.event.Detail, ""))
	assert.Equal(t, "github:bob", ptr.Deref(created.event.Actor, ""))

	deleted := buildExceptionDeletedActivity(makeExc(hibernatorv1alpha1.ExceptionStateActive, "2"), "", now)
	assert.Equal(t, v1.ActivityEventKindExceptionDeleted, deleted.event.Kind)
	assert.Equal(t, "Exception release-freeze deleted", deleted.event.Title)

	// Pending -> Active
	cands := diffExceptionUpdate(makeExc(hibernatorv1alpha1.ExceptionStatePending, "2"), makeExc(hibernatorv1alpha1.ExceptionStateActive, "3"), now)
	require.Len(t, cands, 1)
	assert.Equal(t, v1.ActivityEventKindExceptionStateChanged, cands[0].event.Kind)
	assert.Equal(t, v1.ActivitySeverityInfo, cands[0].event.Severity)
	assert.Equal(t, "Exception release-freeze is now Active", cands[0].event.Title)

	// Active -> Expired
	cands = diffExceptionUpdate(makeExc(hibernatorv1alpha1.ExceptionStateActive, "3"), makeExc(hibernatorv1alpha1.ExceptionStateExpired, "4"), now)
	require.Len(t, cands, 1)
	assert.Equal(t, v1.ActivitySeverityInfo, cands[0].event.Severity)
	assert.Equal(t, "Exception release-freeze is now Expired", cands[0].event.Title)

	// Active -> Detached (warning)
	cands = diffExceptionUpdate(makeExc(hibernatorv1alpha1.ExceptionStateActive, "4"), makeExc(hibernatorv1alpha1.ExceptionStateDetached, "5"), now)
	require.Len(t, cands, 1)
	assert.Equal(t, v1.ActivitySeverityWarning, cands[0].event.Severity)
	assert.Equal(t, "Exception release-freeze is Detached", cands[0].event.Title)
	assert.Equal(t, "Target plan staging-app no longer exists", ptr.Deref(cands[0].event.Detail, ""))

	// Noise: "" -> Pending or unchanged state
	assert.Empty(t, diffExceptionUpdate(makeExc("", "1"), makeExc(hibernatorv1alpha1.ExceptionStatePending, "2"), now))
	assert.Empty(t, diffExceptionUpdate(makeExc(hibernatorv1alpha1.ExceptionStateActive, "3"), makeExc(hibernatorv1alpha1.ExceptionStateActive, "4"), now))
}

func TestDiffConnectorEvents(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	makeCP := func(ready bool, cond *metav1.Condition, msg, rv string) *hibernatorv1alpha1.CloudProvider {
		cp := &hibernatorv1alpha1.CloudProvider{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:       "team-a",
				Name:            "aws-dev",
				UID:             types.UID("uid-cp-1"),
				ResourceVersion: rv,
			},
			Status: hibernatorv1alpha1.CloudProviderStatus{
				Ready:   ready,
				Message: msg,
			},
		}
		if cond != nil {
			cp.Status.Conditions = []metav1.Condition{*cond}
		}
		return cp
	}

	t.Run("created and deleted for CloudProvider and K8SCluster", func(t *testing.T) {
		cp := makeCP(false, nil, "", "1")
		c, ok := buildConnectorCreatedActivity(cp, "github:alice", now)
		require.True(t, ok)
		assert.Equal(t, v1.ActivityEventKindConnectorCreated, c.event.Kind)
		assert.Equal(t, "CloudProvider aws-dev created", c.event.Title)
		assert.Equal(t, "github:alice", ptr.Deref(c.event.Actor, ""))

		kc := &hibernatorv1alpha1.K8SCluster{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "dev-eks", UID: types.UID("uid-kc-1")},
		}
		d, ok := buildConnectorDeletedActivity(kc, "", now)
		require.True(t, ok)
		assert.Equal(t, v1.ActivityEventKindConnectorDeleted, d.event.Kind)
		assert.Equal(t, "K8SCluster dev-eks deleted", d.event.Title)
		assert.Equal(t, "connector.deleted|K8SCluster|team-a/dev-eks|uid-kc-1", d.dedupeKey)
	})

	t.Run("degraded and recovered transitions", func(t *testing.T) {
		// Ready true -> false with ProbeFailed
		oldCP := makeCP(true, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: hibernatorv1alpha1.ReasonReady}, "", "10")
		newCP := makeCP(false, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: hibernatorv1alpha1.ReasonProbeFailed, Message: "STS AccessDenied"}, "", "11")
		cands := diffCloudProviderUpdate(oldCP, newCP, now)
		require.Len(t, cands, 1)
		assert.Equal(t, v1.ActivityEventKindConnectorDegraded, cands[0].event.Kind)
		assert.Equal(t, v1.ActivitySeverityWarning, cands[0].event.Severity)
		assert.Equal(t, "CloudProvider aws-dev is Not Ready", cands[0].event.Title)
		assert.Equal(t, "STS AccessDenied", ptr.Deref(cands[0].event.Detail, ""))

		// Unprobed (ready=false, no condition) -> Ready=False with AuthFailed
		unprobed := makeCP(false, nil, "", "12")
		failed := makeCP(false, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: hibernatorv1alpha1.ReasonAuthFailed, Message: "invalid credentials"}, "", "13")
		cands = diffCloudProviderUpdate(unprobed, failed, now)
		require.Len(t, cands, 1)
		assert.Equal(t, v1.ActivityEventKindConnectorDegraded, cands[0].event.Kind)

		// Recovery false -> true
		recovered := makeCP(true, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: hibernatorv1alpha1.ReasonReady}, "ok", "14")
		cands = diffCloudProviderUpdate(failed, recovered, now)
		require.Len(t, cands, 1)
		assert.Equal(t, v1.ActivityEventKindConnectorRecovered, cands[0].event.Kind)
		assert.Equal(t, v1.ActivitySeveritySuccess, cands[0].event.Severity)
		assert.Equal(t, "CloudProvider aws-dev is Ready", cands[0].event.Title)
	})

	t.Run("noise exclusions: probe refreshes, NotInUse, Unverified, repeated failure", func(t *testing.T) {
		ready1 := makeCP(true, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: hibernatorv1alpha1.ReasonReady}, "", "20")
		ready2 := makeCP(true, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: hibernatorv1alpha1.ReasonReady}, "", "21")
		ready2.Status.LastProbeTime = &metav1.Time{Time: now}
		assert.Empty(t, diffCloudProviderUpdate(ready1, ready2, now))

		// Transition to NotInUse must NOT emit degraded
		notInUse := makeCP(false, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: hibernatorv1alpha1.ReasonNotInUse}, "", "22")
		assert.Empty(t, diffCloudProviderUpdate(ready1, notInUse, now))
		assert.Empty(t, diffCloudProviderUpdate(makeCP(false, nil, "", "21"), notInUse, now))

		// Transition to Unverified must NOT emit degraded
		unverified := makeCP(false, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: hibernatorv1alpha1.ReasonUnverified}, "", "23")
		assert.Empty(t, diffCloudProviderUpdate(makeCP(false, nil, "", "21"), unverified, now))

		// Repeated probe failure when already degraded must NOT emit again
		deg1 := makeCP(false, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: hibernatorv1alpha1.ReasonProbeFailed, Message: "timeout"}, "", "24")
		deg2 := makeCP(false, &metav1.Condition{Type: hibernatorv1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: hibernatorv1alpha1.ReasonProbeFailed, Message: "timeout again"}, "", "25")
		assert.Empty(t, diffCloudProviderUpdate(deg1, deg2, now))
	})

	t.Run("K8SCluster degraded and recovered", func(t *testing.T) {
		oldKC := &hibernatorv1alpha1.K8SCluster{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "eks-1", ResourceVersion: "1"},
			Status:     hibernatorv1alpha1.K8SClusterStatus{Ready: true},
		}
		newKC := &hibernatorv1alpha1.K8SCluster{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "eks-1", ResourceVersion: "2"},
			Status:     hibernatorv1alpha1.K8SClusterStatus{Ready: false, Message: "cluster unreachable"},
		}
		cands := diffK8SClusterUpdate(oldKC, newKC, now)
		require.Len(t, cands, 1)
		assert.Equal(t, v1.ActivityEventKindConnectorDegraded, cands[0].event.Kind)
		assert.Equal(t, v1.FleetStreamResourceKindK8SCluster, cands[0].event.ResourceKind)
		assert.Equal(t, "K8SCluster eks-1 is Not Ready", cands[0].event.Title)
	})
}

func TestSeedActivityStore(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	scheme := runtime.NewScheme()
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	t1 := now.Add(-10 * 24 * time.Hour) // older than 7d -> excluded
	t2 := now.Add(-48 * time.Hour)      // cycle 1 (skipped because > 2 cycles)
	t3 := now.Add(-24 * time.Hour)      // cycle 2 shutdown
	t4 := now.Add(-18 * time.Hour)      // cycle 2 wakeup
	t5 := now.Add(-12 * time.Hour)      // cycle 3 shutdown (failed)
	t6 := now.Add(-6 * time.Hour)       // current Error transition newer than t5
	t7 := now.Add(-4 * time.Hour)       // suspended plan
	t8 := now.Add(-2 * time.Hour)       // exception Detached
	t9 := now.Add(-1 * time.Hour)       // degraded CloudProvider

	planWithHistory := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "app"},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:              hibernatorv1alpha1.PhaseError,
			LastTransitionTime: &metav1.Time{Time: t6},
			ErrorMessage:       "EKS nodegroup scale error",
			ExecutionHistory: []hibernatorv1alpha1.ExecutionCycle{
				{
					CycleID:           "c0-old",
					ShutdownExecution: &hibernatorv1alpha1.ExecutionOperationSummary{Operation: hibernatorv1alpha1.OperationHibernate, StartTime: metav1.Time{Time: t1}, Success: true},
				},
				{
					CycleID:           "c1-pruned-by-2-cycle-cap",
					ShutdownExecution: &hibernatorv1alpha1.ExecutionOperationSummary{Operation: hibernatorv1alpha1.OperationHibernate, StartTime: metav1.Time{Time: t2}, Success: true},
				},
				{
					CycleID: "c2",
					ShutdownExecution: &hibernatorv1alpha1.ExecutionOperationSummary{
						Operation: hibernatorv1alpha1.OperationHibernate,
						StartTime: metav1.Time{Time: t3.Add(-10 * time.Minute)},
						EndTime:   &metav1.Time{Time: t3},
						Success:   true,
					},
					WakeupExecution: &hibernatorv1alpha1.ExecutionOperationSummary{
						Operation: hibernatorv1alpha1.OperationWakeUp,
						StartTime: metav1.Time{Time: t4.Add(-10 * time.Minute)},
						EndTime:   &metav1.Time{Time: t4},
						Success:   true,
					},
				},
				{
					CycleID: "c3",
					ShutdownExecution: &hibernatorv1alpha1.ExecutionOperationSummary{
						Operation:    hibernatorv1alpha1.OperationHibernate,
						StartTime:    metav1.Time{Time: t5},
						Success:      false,
						ErrorMessage: "RDS failed",
					},
				},
			},
		},
	}

	suspendedPlan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   "team-a",
			Name:        "paused",
			Annotations: map[string]string{wellknown.AnnotationSuspendReason: "release window"},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:              hibernatorv1alpha1.PhaseSuspended,
			LastTransitionTime: &metav1.Time{Time: t7},
		},
	}

	detachedExc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "old-freeze"},
		Spec:       hibernatorv1alpha1.ScheduleExceptionSpec{PlanRef: hibernatorv1alpha1.PlanReference{Name: "gone"}},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{
			State:      hibernatorv1alpha1.ExceptionStateDetached,
			DetachedAt: &metav1.Time{Time: t8},
		},
	}

	pendingExc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "future"},
		Status:     hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStatePending},
	}

	degradedCP := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "aws-bad"},
		Status: hibernatorv1alpha1.CloudProviderStatus{
			Ready: false,
			Conditions: []metav1.Condition{{
				Type:               hibernatorv1alpha1.ConditionReady,
				Status:             metav1.ConditionFalse,
				Reason:             hibernatorv1alpha1.ReasonProbeFailed,
				Message:            "invalid token",
				LastTransitionTime: metav1.Time{Time: t9},
			}},
		},
	}

	notInUseCP := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "aws-unused"},
		Status: hibernatorv1alpha1.CloudProviderStatus{
			Ready: false,
			Conditions: []metav1.Condition{{
				Type:               hibernatorv1alpha1.ConditionReady,
				Status:             metav1.ConditionFalse,
				Reason:             hibernatorv1alpha1.ReasonNotInUse,
				LastTransitionTime: metav1.Time{Time: t9},
			}},
		},
	}

	fc := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		planWithHistory, suspendedPlan, detachedExc, pendingExc, degradedCP, notInUseCP,
	).Build()

	store := NewMemoryActivityStore(20)
	require.NoError(t, seedActivityStore(context.Background(), fc, store, now))

	items, err := store.List(context.Background())
	require.NoError(t, err)
	// Expected (newest first): t9 (degraded CP), t8 (detached exc), t7 (suspended plan),
	// t6 (current Error), t5 (c3 shutdown failed), t4 (c2 wakeup), t3 (c2 shutdown).
	require.Len(t, items, 7)

	for _, ev := range items {
		assert.True(t, strings.HasPrefix(ev.Id, "seed:"), "seeded ID must use seed: prefix: %s", ev.Id)
	}
	assert.Equal(t, v1.ActivityEventKindConnectorDegraded, items[0].Kind)
	assert.Equal(t, t9, items[0].Timestamp)
	assert.Equal(t, v1.ActivityEventKindExceptionStateChanged, items[1].Kind)
	assert.Equal(t, v1.ActivitySeverityWarning, items[1].Severity)
	assert.Equal(t, t8, items[1].Timestamp)
	assert.Equal(t, "paused suspended", items[2].Title)
	assert.Equal(t, t7, items[2].Timestamp)
	assert.Equal(t, v1.ActivityEventKindPlanFailed, items[3].Kind)
	assert.Equal(t, t6, items[3].Timestamp)
	assert.Equal(t, v1.ActivityEventKindPlanFailed, items[4].Kind)
	assert.Equal(t, t5, items[4].Timestamp)
	assert.Equal(t, "app is now Active", items[5].Title)
	assert.Equal(t, t4, items[5].Timestamp)
	assert.Equal(t, "app is now Hibernated", items[6].Title)
	assert.Equal(t, t3, items[6].Timestamp)

	// Seeding again when non-empty must be a no-op.
	require.NoError(t, seedActivityStore(context.Background(), fc, store, now.Add(time.Minute)))
	itemsAfter, err := store.List(context.Background())
	require.NoError(t, err)
	assert.Equal(t, items, itemsAfter)
}
