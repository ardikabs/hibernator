/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const (
	activitySeedLookback   = 7 * 24 * time.Hour
	activitySeedMaxCycles  = 2
	activityLiveIDPrefix   = "evt"
	activitySeedIDPrefix   = "seed"
)

type activityCandidate struct {
	event     v1.ActivityEvent
	dedupeKey string
}

func activityDedupeKey(
	kind v1.ActivityEventKind,
	resourceKind v1.FleetStreamResourceKind,
	namespace, name, token string,
) string {
	return fmt.Sprintf("%s|%s|%s/%s|%s", kind, resourceKind, namespace, name, token)
}

func activityEventID(prefix, key string) string {
	sum := sha256.Sum256([]byte(key))
	return prefix + ":" + hex.EncodeToString(sum[:8])
}

func objectIdentityToken(obj client.Object) string {
	if uid := string(obj.GetUID()); uid != "" {
		return uid
	}
	return obj.GetResourceVersion()
}

// --- HibernatePlan activity builders & semantic diff ---

func buildPlanCreatedActivity(plan *hibernatorv1alpha1.HibernatePlan, actor string, now time.Time) activityCandidate {
	kind := v1.ActivityEventKindPlanCreated
	rk := v1.FleetStreamResourceKindHibernatePlan
	dedupe := activityDedupeKey(kind, rk, plan.Namespace, plan.Name, objectIdentityToken(plan))
	return activityCandidate{
		dedupeKey: dedupe,
		event: v1.ActivityEvent{
			Id:           activityEventID(activityLiveIDPrefix, dedupe),
			Timestamp:    now.UTC(),
			Category:     v1.ActivityCategoryPlan,
			Kind:         kind,
			Severity:     v1.ActivitySeverityInfo,
			ResourceKind: rk,
			Namespace:    plan.Namespace,
			Name:         plan.Name,
			Title:        fmt.Sprintf("Plan %s created", plan.Name),
			Actor:        optString(actor),
		},
	}
}

func buildPlanDeletedActivity(plan *hibernatorv1alpha1.HibernatePlan, actor string, now time.Time) activityCandidate {
	kind := v1.ActivityEventKindPlanDeleted
	rk := v1.FleetStreamResourceKindHibernatePlan
	dedupe := activityDedupeKey(kind, rk, plan.Namespace, plan.Name, objectIdentityToken(plan))
	return activityCandidate{
		dedupeKey: dedupe,
		event: v1.ActivityEvent{
			Id:           activityEventID(activityLiveIDPrefix, dedupe),
			Timestamp:    now.UTC(),
			Category:     v1.ActivityCategoryPlan,
			Kind:         kind,
			Severity:     v1.ActivitySeverityInfo,
			ResourceKind: rk,
			Namespace:    plan.Namespace,
			Name:         plan.Name,
			Title:        fmt.Sprintf("Plan %s deleted", plan.Name),
			Actor:        optString(actor),
		},
	}
}

func buildPlanActionActivity(
	plan *hibernatorv1alpha1.HibernatePlan,
	action v1.PlanAction,
	actor string,
	detail string,
	now time.Time,
) activityCandidate {
	kind := v1.ActivityEventKindPlanAction
	rk := v1.FleetStreamResourceKindHibernatePlan
	dedupe := activityDedupeKey(kind, rk, plan.Namespace, plan.Name, plan.ResourceVersion)
	title := fmt.Sprintf("Manual %s requested on %s", action, plan.Name)
	if actor != "" {
		title = fmt.Sprintf("%s triggered %s on %s", actor, action, plan.Name)
	}
	return activityCandidate{
		dedupeKey: dedupe,
		event: v1.ActivityEvent{
			Id:           activityEventID(activityLiveIDPrefix, dedupe),
			Timestamp:    now.UTC(),
			Category:     v1.ActivityCategoryPlan,
			Kind:         kind,
			Severity:     v1.ActivitySeverityInfo,
			ResourceKind: rk,
			Namespace:    plan.Namespace,
			Name:         plan.Name,
			Title:        title,
			Detail:       optString(detail),
			Actor:        optString(actor),
			Phase:        planPhasePtr(plan.Status.Phase),
			Trigger:      optString(string(action)),
		},
	}
}

func diffPlanUpdate(oldPlan, newPlan *hibernatorv1alpha1.HibernatePlan, now time.Time) []activityCandidate {
	if oldPlan == nil || newPlan == nil {
		return nil
	}

	var out []activityCandidate
	if cand, ok := diffPlanPhase(oldPlan, newPlan, now); ok {
		out = append(out, cand)
	}
	if cand, ok := diffPlanControlAction(oldPlan, newPlan, now); ok {
		out = append(out, cand)
	}
	return out
}

func diffPlanPhase(oldPlan, newPlan *hibernatorv1alpha1.HibernatePlan, now time.Time) (activityCandidate, bool) {
	oldPhase := oldPlan.Status.Phase
	newPhase := newPlan.Status.Phase
	if newPhase == "" || oldPhase == newPhase {
		return activityCandidate{}, false
	}

	rk := v1.FleetStreamResourceKindHibernatePlan
	var (
		kind     v1.ActivityEventKind
		severity v1.ActivitySeverity
		title    string
		detail   string
	)

	switch {
	case newPhase == hibernatorv1alpha1.PhaseError:
		kind = v1.ActivityEventKindPlanFailed
		severity = v1.ActivitySeverityError
		title = fmt.Sprintf("%s entered Error", newPlan.Name)
		detail = newPlan.Status.ErrorMessage

	case newPhase == hibernatorv1alpha1.PhaseSuspended:
		kind = v1.ActivityEventKindPlanPhaseChanged
		severity = v1.ActivitySeverityInfo
		title = fmt.Sprintf("%s suspended", newPlan.Name)
		detail = planSuspendDetail(newPlan)

	case oldPhase == hibernatorv1alpha1.PhaseError:
		kind = v1.ActivityEventKindPlanRecovered
		severity = v1.ActivitySeveritySuccess
		title = fmt.Sprintf("%s recovered to %s", newPlan.Name, newPhase)
		detail = planTriggerDetail(newPlan.Status.OperationTrigger)

	case (oldPhase == hibernatorv1alpha1.PhaseHibernating && newPhase == hibernatorv1alpha1.PhaseHibernated) ||
		(oldPhase == hibernatorv1alpha1.PhaseWakingUp && newPhase == hibernatorv1alpha1.PhaseActive):
		kind = v1.ActivityEventKindPlanPhaseChanged
		severity = v1.ActivitySeveritySuccess
		title = fmt.Sprintf("%s is now %s", newPlan.Name, newPhase)
		detail = planTriggerDetail(newPlan.Status.OperationTrigger)

	case newPhase == hibernatorv1alpha1.PhaseHibernating:
		kind = v1.ActivityEventKindPlanPhaseChanged
		severity = v1.ActivitySeverityInfo
		title = fmt.Sprintf("%s started Hibernating", newPlan.Name)
		detail = planTriggerDetail(newPlan.Status.OperationTrigger)

	case newPhase == hibernatorv1alpha1.PhaseWakingUp:
		kind = v1.ActivityEventKindPlanPhaseChanged
		severity = v1.ActivitySeverityInfo
		title = fmt.Sprintf("%s started WakingUp", newPlan.Name)
		detail = planTriggerDetail(newPlan.Status.OperationTrigger)

	default:
		return activityCandidate{}, false
	}

	dedupe := activityDedupeKey(kind, rk, newPlan.Namespace, newPlan.Name, newPlan.ResourceVersion)
	return activityCandidate{
		dedupeKey: dedupe,
		event: v1.ActivityEvent{
			Id:            activityEventID(activityLiveIDPrefix, dedupe),
			Timestamp:     now.UTC(),
			Category:      v1.ActivityCategoryPlan,
			Kind:          kind,
			Severity:      severity,
			ResourceKind:  rk,
			Namespace:     newPlan.Namespace,
			Name:          newPlan.Name,
			Title:         title,
			Detail:        optString(detail),
			Phase:         planPhasePtr(newPhase),
			PreviousPhase: planPhasePtr(oldPhase),
			Operation:     optString(string(newPlan.Status.CurrentOperation)),
			Trigger:       optString(string(newPlan.Status.OperationTrigger)),
		},
	}, true
}

// diffPlanControlAction detects manual actions applied via control annotations or spec.suspend.
// Controller consumption of one-shot annotations (restart, retry-now, revert) and controller-driven
// expiry/revert/suspension cleanups are intentionally ignored so only operator intent emits a
// plan.action event.
func diffPlanControlAction(oldPlan, newPlan *hibernatorv1alpha1.HibernatePlan, now time.Time) (activityCandidate, bool) {
	oldAnn := oldPlan.Annotations
	newAnn := newPlan.Annotations

	isRevertFromSuspended := oldPlan.Status.Phase == hibernatorv1alpha1.PhaseSuspended &&
		(oldAnn[wellknown.AnnotationRevert] == "true" || newAnn[wellknown.AnnotationRevert] == "true")

	if oldPlan.Spec.Suspend != newPlan.Spec.Suspend {
		if newPlan.Spec.Suspend {
			if oldAnn[wellknown.AnnotationRevert] == "true" &&
				newAnn[wellknown.AnnotationRevert] == "" &&
				newAnn[wellknown.AnnotationSuspendReason] == "revert" {
				return activityCandidate{}, false
			}
			return buildPlanActionActivity(newPlan, v1.PlanActionSuspend, "", "spec.suspend set to true", now), true
		}
		if isExpiredTimestamp(oldAnn[wellknown.AnnotationSuspendUntil], now) || isRevertFromSuspended {
			return activityCandidate{}, false
		}
		return buildPlanActionActivity(newPlan, v1.PlanActionResume, "", "spec.suspend set to false", now), true
	}

	switch {
	case newAnn[wellknown.AnnotationRevert] == "true" && oldAnn[wellknown.AnnotationRevert] != "true":
		return buildPlanActionActivity(newPlan, v1.PlanActionRevert, "", "revert annotation applied", now), true

	case newAnn[wellknown.AnnotationRetryNow] == "true" && oldAnn[wellknown.AnnotationRetryNow] != "true":
		return buildPlanActionActivity(newPlan, v1.PlanActionRetry, "", "retry-now annotation applied", now), true

	case newAnn[wellknown.AnnotationRestart] == "true" && oldAnn[wellknown.AnnotationRestart] != "true":
		return buildPlanActionActivity(newPlan, v1.PlanActionRestart, "", "restart annotation applied", now), true

	case newAnn[wellknown.AnnotationOverrideAction] == "true" &&
		(oldAnn[wellknown.AnnotationOverrideAction] != "true" ||
			oldAnn[wellknown.AnnotationOverridePhaseTarget] != newAnn[wellknown.AnnotationOverridePhaseTarget] ||
			oldAnn[wellknown.AnnotationOverrideUntil] != newAnn[wellknown.AnnotationOverrideUntil]):
		detail := "override activated"
		if target := newAnn[wellknown.AnnotationOverridePhaseTarget]; target != "" {
			detail = fmt.Sprintf("override target: %s", target)
		}
		if until := newAnn[wellknown.AnnotationOverrideUntil]; until != "" {
			detail += fmt.Sprintf(" until %s", until)
		}
		return buildPlanActionActivity(newPlan, v1.PlanActionOverride, "", detail, now), true

	case oldAnn[wellknown.AnnotationOverrideAction] == "true" && newAnn[wellknown.AnnotationOverrideAction] != "true":
		if (oldAnn[wellknown.AnnotationSuspendedAtPhase] == "" && newAnn[wellknown.AnnotationSuspendedAtPhase] != "") ||
			isExpiredTimestamp(oldAnn[wellknown.AnnotationOverrideUntil], now) {
			return activityCandidate{}, false
		}
		return buildPlanActionActivity(newPlan, v1.PlanActionCancelOverride, "", "override removed", now), true

	case newAnn[wellknown.AnnotationSuspendUntil] != "" && newAnn[wellknown.AnnotationSuspendUntil] != oldAnn[wellknown.AnnotationSuspendUntil]:
		// Skip controller-driven auto-suspend set while consuming the revert annotation;
		// the accompanying phase transition to Suspended already records it.
		if oldAnn[wellknown.AnnotationRevert] == "true" &&
			newAnn[wellknown.AnnotationRevert] == "" &&
			newAnn[wellknown.AnnotationSuspendReason] == "revert" {
			return activityCandidate{}, false
		}
		detail := fmt.Sprintf("suspended until %s", newAnn[wellknown.AnnotationSuspendUntil])
		if reason := newAnn[wellknown.AnnotationSuspendReason]; reason != "" {
			detail += " (" + reason + ")"
		}
		return buildPlanActionActivity(newPlan, v1.PlanActionSuspend, "", detail, now), true

	case oldAnn[wellknown.AnnotationSuspendUntil] != "" && newAnn[wellknown.AnnotationSuspendUntil] == "":
		if isExpiredTimestamp(oldAnn[wellknown.AnnotationSuspendUntil], now) || isRevertFromSuspended {
			return activityCandidate{}, false
		}
		return buildPlanActionActivity(newPlan, v1.PlanActionResume, "", "suspend-until removed", now), true
	}

	return activityCandidate{}, false
}

func isExpiredTimestamp(raw string, now time.Time) bool {
	if raw == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return false
	}
	return !now.Before(t)
}

func planTriggerDetail(trigger hibernatorv1alpha1.OperationTrigger) string {
	if trigger == "" {
		return ""
	}
	return fmt.Sprintf("Trigger: %s", trigger)
}

func planSuspendDetail(plan *hibernatorv1alpha1.HibernatePlan) string {
	if reason := plan.Annotations[wellknown.AnnotationSuspendReason]; reason != "" {
		return reason
	}
	if plan.Spec.Suspend {
		return "Suspended via spec.suspend"
	}
	return planTriggerDetail(plan.Status.OperationTrigger)
}

// --- ScheduleException activity builders & semantic diff ---

func buildExceptionCreatedActivity(exc *hibernatorv1alpha1.ScheduleException, actor string, now time.Time) activityCandidate {
	kind := v1.ActivityEventKindExceptionCreated
	rk := v1.FleetStreamResourceKindScheduleException
	dedupe := activityDedupeKey(kind, rk, exc.Namespace, exc.Name, objectIdentityToken(exc))
	return activityCandidate{
		dedupeKey: dedupe,
		event: v1.ActivityEvent{
			Id:           activityEventID(activityLiveIDPrefix, dedupe),
			Timestamp:    now.UTC(),
			Category:     v1.ActivityCategoryException,
			Kind:         kind,
			Severity:     v1.ActivitySeverityInfo,
			ResourceKind: rk,
			Namespace:    exc.Namespace,
			Name:         exc.Name,
			Title:        fmt.Sprintf("Exception %s created", exc.Name),
			Detail:       optString(exceptionTargetDetail(exc)),
			Actor:        optString(actor),
		},
	}
}

func buildExceptionDeletedActivity(exc *hibernatorv1alpha1.ScheduleException, actor string, now time.Time) activityCandidate {
	kind := v1.ActivityEventKindExceptionDeleted
	rk := v1.FleetStreamResourceKindScheduleException
	dedupe := activityDedupeKey(kind, rk, exc.Namespace, exc.Name, objectIdentityToken(exc))
	return activityCandidate{
		dedupeKey: dedupe,
		event: v1.ActivityEvent{
			Id:           activityEventID(activityLiveIDPrefix, dedupe),
			Timestamp:    now.UTC(),
			Category:     v1.ActivityCategoryException,
			Kind:         kind,
			Severity:     v1.ActivitySeverityInfo,
			ResourceKind: rk,
			Namespace:    exc.Namespace,
			Name:         exc.Name,
			Title:        fmt.Sprintf("Exception %s deleted", exc.Name),
			Actor:        optString(actor),
		},
	}
}

func diffExceptionUpdate(oldExc, newExc *hibernatorv1alpha1.ScheduleException, now time.Time) []activityCandidate {
	if oldExc == nil || newExc == nil || oldExc.Status.State == newExc.Status.State {
		return nil
	}

	ev, ok := buildExceptionStateEvent(newExc, activityLiveIDPrefix, "", now.UTC())
	if !ok {
		return nil
	}
	dedupe := activityDedupeKey(ev.Kind, ev.ResourceKind, newExc.Namespace, newExc.Name, newExc.ResourceVersion)
	ev.Id = activityEventID(activityLiveIDPrefix, dedupe)
	return []activityCandidate{{event: ev, dedupeKey: dedupe}}
}

func buildExceptionStateEvent(
	exc *hibernatorv1alpha1.ScheduleException,
	idPrefix string,
	idKey string,
	ts time.Time,
) (v1.ActivityEvent, bool) {
	var (
		severity v1.ActivitySeverity
		title    string
		detail   string
	)
	switch exc.Status.State {
	case hibernatorv1alpha1.ExceptionStateActive:
		severity = v1.ActivitySeverityInfo
		title = fmt.Sprintf("Exception %s is now Active", exc.Name)
		detail = exc.Status.Message
		if detail == "" {
			detail = exceptionTargetDetail(exc)
		}
	case hibernatorv1alpha1.ExceptionStateExpired:
		severity = v1.ActivitySeverityInfo
		title = fmt.Sprintf("Exception %s is now Expired", exc.Name)
		detail = exc.Status.Message
		if detail == "" {
			detail = exceptionTargetDetail(exc)
		}
	case hibernatorv1alpha1.ExceptionStateDetached:
		severity = v1.ActivitySeverityWarning
		title = fmt.Sprintf("Exception %s is Detached", exc.Name)
		detail = exc.Status.Message
		if detail == "" && exc.Spec.PlanRef.Name != "" {
			detail = fmt.Sprintf("Target plan %s no longer exists", exc.Spec.PlanRef.Name)
		}
	default:
		return v1.ActivityEvent{}, false
	}

	ev := v1.ActivityEvent{
		Timestamp:    ts.UTC(),
		Category:     v1.ActivityCategoryException,
		Kind:         v1.ActivityEventKindExceptionStateChanged,
		Severity:     severity,
		ResourceKind: v1.FleetStreamResourceKindScheduleException,
		Namespace:    exc.Namespace,
		Name:         exc.Name,
		Title:        title,
		Detail:       optString(detail),
	}
	if idKey != "" {
		ev.Id = activityEventID(idPrefix, idKey)
	}
	return ev, true
}

func exceptionTargetDetail(exc *hibernatorv1alpha1.ScheduleException) string {
	if exc.Spec.PlanRef.Name == "" {
		return ""
	}
	if exc.Spec.Type == "" {
		return fmt.Sprintf("for %s", exc.Spec.PlanRef.Name)
	}
	return fmt.Sprintf("%s for %s", exc.Spec.Type, exc.Spec.PlanRef.Name)
}

// --- Connector (CloudProvider & K8SCluster) activity builders & semantic diff ---

func connectorFleetResourceKind(obj client.Object) (v1.FleetStreamResourceKind, bool) {
	switch obj.(type) {
	case *hibernatorv1alpha1.CloudProvider:
		return v1.FleetStreamResourceKindCloudProvider, true
	case *hibernatorv1alpha1.K8SCluster:
		return v1.FleetStreamResourceKindK8SCluster, true
	default:
		return "", false
	}
}

func buildConnectorCreatedActivity(obj client.Object, actor string, now time.Time) (activityCandidate, bool) {
	rk, ok := connectorFleetResourceKind(obj)
	if !ok {
		return activityCandidate{}, false
	}
	kind := v1.ActivityEventKindConnectorCreated
	dedupe := activityDedupeKey(kind, rk, obj.GetNamespace(), obj.GetName(), objectIdentityToken(obj))
	return activityCandidate{
		dedupeKey: dedupe,
		event: v1.ActivityEvent{
			Id:           activityEventID(activityLiveIDPrefix, dedupe),
			Timestamp:    now.UTC(),
			Category:     v1.ActivityCategoryConnector,
			Kind:         kind,
			Severity:     v1.ActivitySeverityInfo,
			ResourceKind: rk,
			Namespace:    obj.GetNamespace(),
			Name:         obj.GetName(),
			Title:        fmt.Sprintf("%s %s created", rk, obj.GetName()),
			Actor:        optString(actor),
		},
	}, true
}

func buildConnectorDeletedActivity(obj client.Object, actor string, now time.Time) (activityCandidate, bool) {
	rk, ok := connectorFleetResourceKind(obj)
	if !ok {
		return activityCandidate{}, false
	}
	kind := v1.ActivityEventKindConnectorDeleted
	dedupe := activityDedupeKey(kind, rk, obj.GetNamespace(), obj.GetName(), objectIdentityToken(obj))
	return activityCandidate{
		dedupeKey: dedupe,
		event: v1.ActivityEvent{
			Id:           activityEventID(activityLiveIDPrefix, dedupe),
			Timestamp:    now.UTC(),
			Category:     v1.ActivityCategoryConnector,
			Kind:         kind,
			Severity:     v1.ActivitySeverityInfo,
			ResourceKind: rk,
			Namespace:    obj.GetNamespace(),
			Name:         obj.GetName(),
			Title:        fmt.Sprintf("%s %s deleted", rk, obj.GetName()),
			Actor:        optString(actor),
		},
	}, true
}

func diffCloudProviderUpdate(oldCP, newCP *hibernatorv1alpha1.CloudProvider, now time.Time) []activityCandidate {
	if oldCP == nil || newCP == nil {
		return nil
	}
	return diffConnectorStatus(
		v1.FleetStreamResourceKindCloudProvider,
		newCP.Namespace, newCP.Name, newCP.ResourceVersion,
		oldCP.Status.Ready, newCP.Status.Ready,
		oldCP.Status.Conditions, newCP.Status.Conditions,
		newCP.Status.Message, now,
	)
}

func diffK8SClusterUpdate(oldKC, newKC *hibernatorv1alpha1.K8SCluster, now time.Time) []activityCandidate {
	if oldKC == nil || newKC == nil {
		return nil
	}
	return diffConnectorStatus(
		v1.FleetStreamResourceKindK8SCluster,
		newKC.Namespace, newKC.Name, newKC.ResourceVersion,
		oldKC.Status.Ready, newKC.Status.Ready,
		oldKC.Status.Conditions, newKC.Status.Conditions,
		newKC.Status.Message, now,
	)
}

func diffConnectorStatus(
	rk v1.FleetStreamResourceKind,
	namespace, name, newRV string,
	oldReady, newReady bool,
	oldConds, newConds []metav1.Condition,
	newMsg string,
	now time.Time,
) []activityCandidate {
	oldReadyCond := findReadyCondition(oldConds)
	newReadyCond := findReadyCondition(newConds)

	if !oldReady && newReady {
		kind := v1.ActivityEventKindConnectorRecovered
		dedupe := activityDedupeKey(kind, rk, namespace, name, newRV)
		return []activityCandidate{{
			dedupeKey: dedupe,
			event: v1.ActivityEvent{
				Id:           activityEventID(activityLiveIDPrefix, dedupe),
				Timestamp:    now.UTC(),
				Category:     v1.ActivityCategoryConnector,
				Kind:         kind,
				Severity:     v1.ActivitySeveritySuccess,
				ResourceKind: rk,
				Namespace:    namespace,
				Name:         name,
				Title:        fmt.Sprintf("%s %s is Ready", rk, name),
				Detail:       optString(connectorDetail(newReadyCond, newMsg)),
			},
		}}
	}

	// Explicitly suppress non-failure NotReady reasons (NotInUse, Unverified).
	if newReadyCond != nil && isNonDegradedReason(newReadyCond.Reason) {
		return nil
	}

	flippedNotReady := oldReady && !newReady
	condBecameDegraded := !newReady && !isDegradedReadyCondition(oldReadyCond) && isDegradedReadyCondition(newReadyCond)
	if flippedNotReady || condBecameDegraded {
		kind := v1.ActivityEventKindConnectorDegraded
		dedupe := activityDedupeKey(kind, rk, namespace, name, newRV)
		return []activityCandidate{{
			dedupeKey: dedupe,
			event: v1.ActivityEvent{
				Id:           activityEventID(activityLiveIDPrefix, dedupe),
				Timestamp:    now.UTC(),
				Category:     v1.ActivityCategoryConnector,
				Kind:         kind,
				Severity:     v1.ActivitySeverityWarning,
				ResourceKind: rk,
				Namespace:    namespace,
				Name:         name,
				Title:        fmt.Sprintf("%s %s is Not Ready", rk, name),
				Detail:       optString(connectorDetail(newReadyCond, newMsg)),
			},
		}}
	}

	return nil
}

func findReadyCondition(conds []metav1.Condition) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == hibernatorv1alpha1.ConditionReady {
			return &conds[i]
		}
	}
	return nil
}

func isNonDegradedReason(reason string) bool {
	return reason == hibernatorv1alpha1.ReasonNotInUse || reason == hibernatorv1alpha1.ReasonUnverified
}

func isDegradedReadyCondition(cond *metav1.Condition) bool {
	return cond != nil && cond.Status == metav1.ConditionFalse && !isNonDegradedReason(cond.Reason)
}

func connectorDetail(cond *metav1.Condition, statusMsg string) string {
	if cond != nil && cond.Message != "" {
		return cond.Message
	}
	return statusMsg
}

// --- Cold-start seeding (spec §3.3) ---

// seedActivityStore populates an empty ActivityStore with recent fleet history
// derived from cached CRDs within the last 7 days. Seeded events are never
// broadcast over SSE.
func seedActivityStore(ctx context.Context, reader client.Reader, store ActivityStore, now time.Time) error {
	if reader == nil || store == nil {
		return nil
	}

	cutoff := now.UTC().Add(-activitySeedLookback)
	var candidates []v1.ActivityEvent

	var plans hibernatorv1alpha1.HibernatePlanList
	if err := reader.List(ctx, &plans); err != nil {
		return fmt.Errorf("seed activity list HibernatePlans: %w", err)
	}
	for i := range plans.Items {
		candidates = append(candidates, seedPlanCandidates(&plans.Items[i], cutoff)...)
	}

	var exceptions hibernatorv1alpha1.ScheduleExceptionList
	if err := reader.List(ctx, &exceptions); err != nil {
		return fmt.Errorf("seed activity list ScheduleExceptions: %w", err)
	}
	for i := range exceptions.Items {
		if ev, ok := seedExceptionCandidate(&exceptions.Items[i], cutoff); ok {
			candidates = append(candidates, ev)
		}
	}

	var providers hibernatorv1alpha1.CloudProviderList
	if err := reader.List(ctx, &providers); err != nil {
		return fmt.Errorf("seed activity list CloudProviders: %w", err)
	}
	for i := range providers.Items {
		cp := &providers.Items[i]
		if ev, ok := seedConnectorCandidate(
			v1.FleetStreamResourceKindCloudProvider,
			cp.Namespace, cp.Name,
			cp.Status.Ready, cp.Status.Conditions, cp.Status.Message, cutoff,
		); ok {
			candidates = append(candidates, ev)
		}
	}

	var clusters hibernatorv1alpha1.K8SClusterList
	if err := reader.List(ctx, &clusters); err != nil {
		return fmt.Errorf("seed activity list K8SClusters: %w", err)
	}
	for i := range clusters.Items {
		kc := &clusters.Items[i]
		if ev, ok := seedConnectorCandidate(
			v1.FleetStreamResourceKindK8SCluster,
			kc.Namespace, kc.Name,
			kc.Status.Ready, kc.Status.Conditions, kc.Status.Message, cutoff,
		); ok {
			candidates = append(candidates, ev)
		}
	}

	if len(candidates) == 0 {
		return nil
	}

	// Sort oldest -> newest so Store.Seed pushes newest to the front.
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].Timestamp.Equal(candidates[j].Timestamp) {
			return candidates[i].Timestamp.Before(candidates[j].Timestamp)
		}
		return candidates[i].Id < candidates[j].Id
	})

	if cap := store.Capacity(); cap > 0 && len(candidates) > cap {
		candidates = candidates[len(candidates)-cap:]
	}

	return store.Seed(ctx, candidates)
}

func seedPlanCandidates(plan *hibernatorv1alpha1.HibernatePlan, cutoff time.Time) []v1.ActivityEvent {
	var out []v1.ActivityEvent
	var latestHistory time.Time

	cycles := plan.Status.ExecutionHistory
	if len(cycles) > activitySeedMaxCycles {
		cycles = cycles[len(cycles)-activitySeedMaxCycles:]
	}

	for _, cycle := range cycles {
		if op := cycle.ShutdownExecution; op != nil {
			if ev, ts, ok := seedPlanHistoryEvent(plan, cycle.CycleID, op, cutoff); ok {
				out = append(out, ev)
				if ts.After(latestHistory) {
					latestHistory = ts
				}
			}
		}
		if op := cycle.WakeupExecution; op != nil {
			if ev, ts, ok := seedPlanHistoryEvent(plan, cycle.CycleID, op, cutoff); ok {
				out = append(out, ev)
				if ts.After(latestHistory) {
					latestHistory = ts
				}
			}
		}
	}

	if plan.Status.Phase == hibernatorv1alpha1.PhaseError &&
		plan.Status.LastTransitionTime != nil &&
		!plan.Status.LastTransitionTime.IsZero() {
		ts := plan.Status.LastTransitionTime.Time.UTC()
		if !ts.Before(cutoff) && (latestHistory.IsZero() || ts.After(latestHistory)) {
			seedKey := fmt.Sprintf("plan-error|%s/%s|%d", plan.Namespace, plan.Name, ts.UnixNano())
			out = append(out, v1.ActivityEvent{
				Id:           activityEventID(activitySeedIDPrefix, seedKey),
				Timestamp:    ts,
				Category:     v1.ActivityCategoryPlan,
				Kind:         v1.ActivityEventKindPlanFailed,
				Severity:     v1.ActivitySeverityError,
				ResourceKind: v1.FleetStreamResourceKindHibernatePlan,
				Namespace:    plan.Namespace,
				Name:         plan.Name,
				Title:        fmt.Sprintf("%s entered Error", plan.Name),
				Detail:       optString(plan.Status.ErrorMessage),
				Phase:        planPhasePtr(hibernatorv1alpha1.PhaseError),
				Operation:    optString(string(plan.Status.CurrentOperation)),
				Trigger:      optString(string(plan.Status.OperationTrigger)),
			})
		}
	}

	if plan.Status.Phase == hibernatorv1alpha1.PhaseSuspended &&
		plan.Status.LastTransitionTime != nil &&
		!plan.Status.LastTransitionTime.IsZero() {
		ts := plan.Status.LastTransitionTime.Time.UTC()
		if !ts.Before(cutoff) {
			seedKey := fmt.Sprintf("plan-suspended|%s/%s|%d", plan.Namespace, plan.Name, ts.UnixNano())
			out = append(out, v1.ActivityEvent{
				Id:           activityEventID(activitySeedIDPrefix, seedKey),
				Timestamp:    ts,
				Category:     v1.ActivityCategoryPlan,
				Kind:         v1.ActivityEventKindPlanPhaseChanged,
				Severity:     v1.ActivitySeverityInfo,
				ResourceKind: v1.FleetStreamResourceKindHibernatePlan,
				Namespace:    plan.Namespace,
				Name:         plan.Name,
				Title:        fmt.Sprintf("%s suspended", plan.Name),
				Detail:       optString(planSuspendDetail(plan)),
				Phase:        planPhasePtr(hibernatorv1alpha1.PhaseSuspended),
			})
		}
	}

	return out
}

func seedPlanHistoryEvent(
	plan *hibernatorv1alpha1.HibernatePlan,
	cycleID string,
	op *hibernatorv1alpha1.ExecutionOperationSummary,
	cutoff time.Time,
) (v1.ActivityEvent, time.Time, bool) {
	ts := op.StartTime.Time.UTC()
	if op.EndTime != nil && !op.EndTime.IsZero() {
		ts = op.EndTime.Time.UTC()
	}
	if ts.IsZero() || ts.Before(cutoff) {
		return v1.ActivityEvent{}, time.Time{}, false
	}

	seedKey := fmt.Sprintf("plan-history|%s/%s|%s|%s|%d", plan.Namespace, plan.Name, cycleID, op.Operation, ts.UnixNano())
	ev := v1.ActivityEvent{
		Id:           activityEventID(activitySeedIDPrefix, seedKey),
		Timestamp:    ts,
		Category:     v1.ActivityCategoryPlan,
		ResourceKind: v1.FleetStreamResourceKindHibernatePlan,
		Namespace:    plan.Namespace,
		Name:         plan.Name,
		Operation:    optString(string(op.Operation)),
	}

	if op.Success {
		ev.Kind = v1.ActivityEventKindPlanPhaseChanged
		ev.Severity = v1.ActivitySeveritySuccess
		if op.Operation == hibernatorv1alpha1.OperationWakeUp {
			ev.Title = fmt.Sprintf("%s is now Active", plan.Name)
			ev.Phase = planPhasePtr(hibernatorv1alpha1.PhaseActive)
		} else {
			ev.Title = fmt.Sprintf("%s is now Hibernated", plan.Name)
			ev.Phase = planPhasePtr(hibernatorv1alpha1.PhaseHibernated)
		}
	} else {
		ev.Kind = v1.ActivityEventKindPlanFailed
		ev.Severity = v1.ActivitySeverityError
		ev.Title = fmt.Sprintf("%s entered Error", plan.Name)
		ev.Detail = optString(op.ErrorMessage)
		ev.Phase = planPhasePtr(hibernatorv1alpha1.PhaseError)
	}

	return ev, ts, true
}

func seedExceptionCandidate(exc *hibernatorv1alpha1.ScheduleException, cutoff time.Time) (v1.ActivityEvent, bool) {
	var tsPtr *metav1.Time
	switch exc.Status.State {
	case hibernatorv1alpha1.ExceptionStateActive:
		tsPtr = exc.Status.AppliedAt
	case hibernatorv1alpha1.ExceptionStateExpired:
		tsPtr = exc.Status.ExpiredAt
	case hibernatorv1alpha1.ExceptionStateDetached:
		tsPtr = exc.Status.DetachedAt
	default:
		return v1.ActivityEvent{}, false
	}

	if tsPtr == nil || tsPtr.IsZero() {
		return v1.ActivityEvent{}, false
	}
	ts := tsPtr.Time.UTC()
	if ts.Before(cutoff) {
		return v1.ActivityEvent{}, false
	}

	seedKey := fmt.Sprintf("exception|%s/%s|%s|%d", exc.Namespace, exc.Name, exc.Status.State, ts.UnixNano())
	return buildExceptionStateEvent(exc, activitySeedIDPrefix, seedKey, ts)
}

func seedConnectorCandidate(
	rk v1.FleetStreamResourceKind,
	namespace, name string,
	ready bool,
	conds []metav1.Condition,
	statusMsg string,
	cutoff time.Time,
) (v1.ActivityEvent, bool) {
	if ready {
		return v1.ActivityEvent{}, false
	}
	cond := findReadyCondition(conds)
	if !isDegradedReadyCondition(cond) || cond.LastTransitionTime.IsZero() {
		return v1.ActivityEvent{}, false
	}
	ts := cond.LastTransitionTime.Time.UTC()
	if ts.Before(cutoff) {
		return v1.ActivityEvent{}, false
	}
	seedKey := fmt.Sprintf("connector|%s|%s/%s|%d", rk, namespace, name, ts.UnixNano())
	return v1.ActivityEvent{
		Id:           activityEventID(activitySeedIDPrefix, seedKey),
		Timestamp:    ts,
		Category:     v1.ActivityCategoryConnector,
		Kind:         v1.ActivityEventKindConnectorDegraded,
		Severity:     v1.ActivitySeverityWarning,
		ResourceKind: rk,
		Namespace:    namespace,
		Name:         name,
		Title:        fmt.Sprintf("%s %s is Not Ready", rk, name),
		Detail:       optString(connectorDetail(cond, statusMsg)),
	}, true
}
