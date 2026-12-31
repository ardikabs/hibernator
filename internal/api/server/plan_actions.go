/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"

	"k8s.io/utils/clock"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	"github.com/ardikabs/hibernator/internal/api/readiness"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/suspension"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const (
	// defaultSuspendReason matches the kubectl-hibernator suspend --reason default.
	defaultSuspendReason = "User initiated"
	maxSuspendReasonLen  = 256
	// maxActionDurationSeconds keeps durationSeconds*time.Second from overflowing.
	maxActionDurationSeconds = math.MaxInt64 / int64(time.Second)
)

// actionError is a refused action: the status, error code and message to return.
type actionError struct {
	status  int
	code    string
	message string
}

func badAction(format string, args ...any) *actionError {
	return &actionError{status: http.StatusBadRequest, code: "bad_request", message: fmt.Sprintf(format, args...)}
}

func notApplicable(format string, args ...any) *actionError {
	return &actionError{status: http.StatusConflict, code: "action_not_applicable", message: fmt.Sprintf(format, args...)}
}

// annotationPatch is the annotation change an action makes: a value sets the key, nil
// removes it (JSON merge patch null).
type annotationPatch map[string]*string

func (p annotationPatch) set(key, value string) { p[key] = ptr.To(value) }
func (p annotationPatch) remove(keys ...string) {
	for _, k := range keys {
		p[k] = nil
	}
}

// RunPlanAction runs one kubectl-hibernator manual action on a plan.
//
// Every action is a JSON merge patch of metadata.annotations and nothing else. That is
// why there is no ownership (D10) guard here, unlike UpdatePlan and DeletePlan: a GitOps
// tool compares the fields its manifest declares, and these controller-control
// annotations are never in the manifest, so writing them causes no drift and is not
// reverted by self-heal. Suspension in particular is annotation-only (see
// internal/suspension); a plan suspended through spec.suspend is left to its spec.
func (s *Server) RunPlanAction(w http.ResponseWriter, r *http.Request, namespace string, name string, action v1.PlanAction) {
	principal, _ := auth.PrincipalFromContext(r.Context())
	auditAction := "plan." + string(action)

	if !action.Valid() {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("unknown plan action %q", action), nil)
		return
	}
	var req v1.PlanActionRequest
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	// Read live, not from the cache: preconditions such as "phase is Error" must not be
	// judged against a version older than the caller's previous action.
	var plan hibernatorv1alpha1.HibernatePlan
	if err := s.apiReader.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &plan); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, auditAction, string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed %s on HibernatePlan %s/%s", action, namespace, name), err.Error())
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("HibernatePlan %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	now := s.clock.Now()
	patch, message, aerr := planActionPatch(&plan, action, req, now)
	if aerr != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, auditAction, string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed %s on HibernatePlan %s/%s", action, namespace, name), aerr.message)
		writeError(w, aerr.status, aerr.code, aerr.message, nil)
		return
	}

	body, err := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": patch}})
	if err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, auditAction, string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed %s on HibernatePlan %s/%s", action, namespace, name), err.Error())
		writeError(w, http.StatusInternalServerError, "patch_failed", err.Error(), nil)
		return
	}
	if err := s.client.Patch(r.Context(), &plan, client.RawPatch(types.MergePatchType, body)); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, auditAction, string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed %s on HibernatePlan %s/%s", action, namespace, name), err.Error())
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("HibernatePlan %s/%s not found", namespace, name), nil)
			return
		}
		if writeKubeRejection(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "patch_failed", err.Error(), nil)
		return
	}

	subject := ""
	if principal != nil {
		subject = principal.Subject
	}
	s.log.Info("plan action applied", "action", string(action), "namespace", namespace, "name", name, "subject", subject)

	auditSummary := message
	if action == v1.PlanActionSuspend && req.Reason != nil && *req.Reason != "" {
		auditSummary = fmt.Sprintf("%s (reason: %s)", message, *req.Reason)
	} else if ptr.Deref(req.Fresh, false) {
		auditSummary = fmt.Sprintf("%s (fresh=true)", message)
	}
	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, auditAction, string(v1.AuditResourceKindHibernatePlan), namespace, name, auditSummary, "")

	cand := buildPlanActionActivity(&plan, action, subject, message, now.UTC())
	s.recordActivity(r.Context(), cand.event, cand.dedupeKey)
	_ = s.cache.BumpEpoch(r.Context())
	cm := s.loadRestoreConfigMap(r.Context(), plan.Namespace, plan.Name)
	out := toV1Plan(&plan, readiness.Summarize(&plan, cm))
	s.populatePlanSchedule(r.Context(), &plan, &out)
	writeJSON(w, http.StatusOK, v1.PlanActionResponse{Action: action, Message: message, Plan: out})
}

// planActionPatch checks the action's parameters and preconditions against plan, mirroring
// the matching kubectl-hibernator command, and returns the annotation patch to apply.
func planActionPatch(plan *hibernatorv1alpha1.HibernatePlan, action v1.PlanAction, req v1.PlanActionRequest, now time.Time) (annotationPatch, string, *actionError) {
	if aerr := checkActionFields(action, req); aerr != nil {
		return nil, "", aerr
	}
	ref := plan.Namespace + "/" + plan.Name
	if plan.DeletionTimestamp != nil {
		return nil, "", notApplicable("HibernatePlan %s is being deleted", ref)
	}

	patch := annotationPatch{}
	switch action {
	case v1.PlanActionSuspend:
		if plan.Spec.Suspend {
			return nil, "", suspendedInSpec(ref, "it is already suspended")
		}
		deadline, aerr := actionDeadline(req, now)
		if aerr != nil {
			return nil, "", aerr
		}
		if deadline.IsZero() {
			return nil, "", badAction("suspend needs a deadline: set until or durationSeconds (the console suspends through the %s annotation, which always ends)", wellknown.AnnotationSuspendUntil)
		}
		reason := ptr.Deref(req.Reason, "")
		if reason == "" {
			reason = defaultSuspendReason
		}
		until := deadline.UTC().Format(time.RFC3339)
		patch.set(wellknown.AnnotationSuspendUntil, until)
		patch.set(wellknown.AnnotationSuspendReason, reason)
		return patch, fmt.Sprintf("HibernatePlan %s suspended until %s", ref, until), nil

	case v1.PlanActionResume:
		if plan.Spec.Suspend {
			return nil, "", suspendedInSpec(ref, "resuming it would mean changing spec")
		}
		if _, ok := plan.Annotations[wellknown.AnnotationSuspendUntil]; !ok {
			return nil, "", notApplicable("HibernatePlan %s is not suspended", ref)
		}
		patch.remove(wellknown.AnnotationSuspendUntil, wellknown.AnnotationSuspendReason)
		return patch, fmt.Sprintf("HibernatePlan %s resumed", ref), nil

	case v1.PlanActionOverride:
		if req.Target == nil || !req.Target.Valid() {
			return nil, "", badAction("override needs target %q or %q", v1.OverridePhaseTargetHibernate, v1.OverridePhaseTargetWakeup)
		}
		if suspension.IsSuspended(plan, now) {
			return nil, "", notApplicable("HibernatePlan %s is suspended; resume it before overriding its schedule", ref)
		}
		if aerr := requireIdlePhase(plan, "override"); aerr != nil {
			return nil, "", aerr
		}
		deadline, aerr := actionDeadline(req, now)
		if aerr != nil {
			return nil, "", aerr
		}
		patch.set(wellknown.AnnotationOverrideAction, "true")
		patch.set(wellknown.AnnotationOverridePhaseTarget, string(*req.Target))
		msg := fmt.Sprintf("Override activated for HibernatePlan %s (target: %s) until cancelled", ref, *req.Target)
		if deadline.IsZero() {
			// A new override without a deadline is indefinite; a deadline left over from an
			// earlier override must not end it.
			patch.remove(wellknown.AnnotationOverrideUntil)
		} else {
			until := deadline.UTC().Format(time.RFC3339)
			patch.set(wellknown.AnnotationOverrideUntil, until)
			msg = fmt.Sprintf("Override activated for HibernatePlan %s (target: %s) until %s", ref, *req.Target, until)
		}
		if ptr.Deref(req.Fresh, false) {
			patch.set(wellknown.AnnotationFresh, "true")
		}
		return patch, msg, nil

	case v1.PlanActionCancelOverride:
		if plan.Annotations[wellknown.AnnotationOverrideAction] != "true" {
			return nil, "", notApplicable("HibernatePlan %s has no active override", ref)
		}
		patch.remove(wellknown.AnnotationOverrideAction, wellknown.AnnotationOverridePhaseTarget, wellknown.AnnotationOverrideUntil)
		return patch, fmt.Sprintf("Override deactivated for HibernatePlan %s; schedule control restored", ref), nil

	case v1.PlanActionRestart:
		if aerr := requireIdlePhase(plan, "restart"); aerr != nil {
			return nil, "", aerr
		}
		if plan.Status.CurrentOperation == "" {
			return nil, "", notApplicable("HibernatePlan %s has no recorded operation (.status.currentOperation is empty); it must complete a hibernation cycle before restart can be used", ref)
		}
		patch.set(wellknown.AnnotationRestart, "true")
		if ptr.Deref(req.Fresh, false) {
			patch.set(wellknown.AnnotationFresh, "true")
		}
		return patch, fmt.Sprintf("Restart triggered for HibernatePlan %s (last operation: %s)", ref, plan.Status.CurrentOperation), nil

	case v1.PlanActionRetry:
		if plan.Status.Phase != hibernatorv1alpha1.PhaseError {
			return nil, "", notApplicable("HibernatePlan %s %s, not Error; retry only applies to failed plans (use restart to re-run the last operation of an Active or Hibernated plan)", ref, phaseText(plan.Status.Phase))
		}
		patch.set(wellknown.AnnotationRetryNow, "true")
		return patch, fmt.Sprintf("Retry triggered for HibernatePlan %s", ref), nil

	case v1.PlanActionRevert:
		if plan.Spec.Suspend {
			return nil, "", suspendedInSpec(ref, "reverting it would mean changing spec")
		}
		switch plan.Status.Phase {
		case hibernatorv1alpha1.PhaseError:
			patch.set(wellknown.AnnotationRevert, "true")
			return patch, fmt.Sprintf("Revert triggered for HibernatePlan %s: targets with live restore data are restored, failed targets are skipped", ref), nil
		case hibernatorv1alpha1.PhaseHibernating:
			patch.set(wellknown.AnnotationRevert, "true")
			return patch, fmt.Sprintf("Revert triggered for HibernatePlan %s: remaining stages will stop, running targets will finish draining, and targets with live restore data will be restored", ref), nil
		case hibernatorv1alpha1.PhaseSuspended:
			if plan.Annotations[wellknown.AnnotationSuspendedAtPhase] != string(hibernatorv1alpha1.PhaseHibernating) {
				return nil, "", notApplicable(
					"HibernatePlan %s is Suspended (suspended at %q), not suspended mid-hibernation; revert only applies to Error, Hibernating, or Suspended (at Hibernating) plans",
					ref, plan.Annotations[wellknown.AnnotationSuspendedAtPhase],
				)
			}
			patch.set(wellknown.AnnotationRevert, "true")
			return patch, fmt.Sprintf("Revert triggered for HibernatePlan %s: suspension will be cleared and targets with live restore data will be restored", ref), nil
		default:
			return nil, "", notApplicable(
				"HibernatePlan %s %s; revert only applies to Error, Hibernating, or Suspended (at Hibernating) plans",
				ref, phaseText(plan.Status.Phase),
			)
		}
	}
	return nil, "", badAction("unknown plan action %q", action)
}

// checkActionFields rejects parameters the action does not take, so a client mistake
// (a deadline sent with restart, say) is not silently ignored.
func checkActionFields(action v1.PlanAction, req v1.PlanActionRequest) *actionError {
	allowed := map[v1.PlanAction][]string{
		v1.PlanActionSuspend:  {"until", "durationSeconds", "reason"},
		v1.PlanActionOverride: {"until", "durationSeconds", "target", "fresh"},
		v1.PlanActionRestart:  {"fresh"},
	}[action]
	given := map[string]bool{
		"until":           req.Until != nil,
		"durationSeconds": req.DurationSeconds != nil,
		"reason":          req.Reason != nil,
		"target":          req.Target != nil,
		"fresh":           req.Fresh != nil,
	}
	for field, set := range given {
		if !set {
			continue
		}
		ok := false
		for _, a := range allowed {
			if a == field {
				ok = true
				break
			}
		}
		if !ok {
			return badAction("%s does not take %q", action, field)
		}
	}
	if req.Reason != nil && len(*req.Reason) > maxSuspendReasonLen {
		return badAction("reason must be at most %d characters", maxSuspendReasonLen)
	}
	return nil
}

// actionDeadline resolves until/durationSeconds to a deadline; zero when neither is set.
func actionDeadline(req v1.PlanActionRequest, now time.Time) (time.Time, *actionError) {
	switch {
	case req.Until != nil && req.DurationSeconds != nil:
		return time.Time{}, badAction("only one of until or durationSeconds can be set")
	case req.DurationSeconds != nil:
		d := *req.DurationSeconds
		if d <= 0 || d > maxActionDurationSeconds {
			return time.Time{}, badAction("durationSeconds must be a positive number of seconds")
		}
		return now.Add(time.Duration(d) * time.Second), nil
	case req.Until != nil:
		if !req.Until.After(now) {
			return time.Time{}, badAction("until %s is not in the future", req.Until.UTC().Format(time.RFC3339))
		}
		return *req.Until, nil
	}
	return time.Time{}, nil
}

func requireIdlePhase(plan *hibernatorv1alpha1.HibernatePlan, verb string) *actionError {
	switch plan.Status.Phase {
	case hibernatorv1alpha1.PhaseActive, hibernatorv1alpha1.PhaseHibernated:
		return nil
	}
	return notApplicable("HibernatePlan %s/%s %s; %s only applies to Active or Hibernated plans (execution phases run to completion naturally)",
		plan.Namespace, plan.Name, phaseText(plan.Status.Phase), verb)
}

func phaseText(phase hibernatorv1alpha1.PlanPhase) string {
	if phase == "" {
		return "has no recorded phase yet (the controller has not reconciled it)"
	}
	return fmt.Sprintf("is in %s phase", phase)
}

func suspendedInSpec(ref, why string) *actionError {
	return &actionError{
		status: http.StatusConflict,
		code:   "suspended_in_spec",
		message: fmt.Sprintf("HibernatePlan %s is suspended through spec.suspend=true and %s; set spec.suspend to false "+
			"in the plan (in Git when it is GitOps-managed, or in the plan form) to resume it", ref, why),
	}
}

// decodeOptionalJSON is decodeJSON for an optional body: an empty body leaves dst zero.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}
	body := http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large",
				fmt.Sprintf("request body exceeds %d bytes", tooLarge.Limit), nil)
			return false
		}
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("read request body: %v", err), nil)
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("invalid JSON body: %v", err), nil)
		return false
	}
	return true
}

// toV1PlanControls summarizes the plan's manual-control state for clients deciding which
// actions apply.
func toV1PlanControls(plan *hibernatorv1alpha1.HibernatePlan, now time.Time) v1.PlanControls {
	c := v1.PlanControls{
		Suspended:       suspension.IsSuspended(plan, now),
		SuspendedInSpec: plan.Spec.Suspend,
	}
	ann := plan.Annotations
	if deadline, ok, err := suspension.Deadline(ann); ok && err == nil {
		c.SuspendUntil = ptr.To(deadline)
	}
	if reason := ann[wellknown.AnnotationSuspendReason]; reason != "" {
		c.SuspendReason = ptr.To(reason)
	}
	if atPhase := ann[wellknown.AnnotationSuspendedAtPhase]; atPhase != "" {
		p := v1.PlanPhase(atPhase)
		if p.Valid() {
			c.SuspendedAtPhase = &p
		}
	}
	if ann[wellknown.AnnotationOverrideAction] == "true" {
		o := &v1.PlanOverrideControl{Target: v1.OverridePhaseTarget(ann[wellknown.AnnotationOverridePhaseTarget])}
		if until, err := time.Parse(time.RFC3339, ann[wellknown.AnnotationOverrideUntil]); err == nil {
			o.Until = ptr.To(until)
		}
		c.Override = o
	}
	switch {
	case ann[wellknown.AnnotationRestart] == "true":
		c.PendingAction = ptr.To(v1.PlanControlsPendingActionRestart)
	case ann[wellknown.AnnotationRetryNow] == "true":
		c.PendingAction = ptr.To(v1.PlanControlsPendingActionRetry)
	case ann[wellknown.AnnotationRevert] == "true":
		c.PendingAction = ptr.To(v1.PlanControlsPendingActionRevert)
	}
	return c
}

// wakeUpLookahead is how many upcoming events nextScheduledWakeUp scans. A wakeup is
// at most one hibernation away; the extra room covers exception boundaries.
const wakeUpLookahead = 4

// nextScheduledWakeUp returns the plan's first scheduled wakeup after now, skipping a
// hibernation that comes first and ignoring suspension. nil when the plan has no
// schedule or none is found.
func nextScheduledWakeUp(clk clock.Clock, plan *hibernatorv1alpha1.HibernatePlan, exceptions []*scheduler.Exception) *time.Time {
	if len(plan.Spec.Schedule.OffHours) == 0 {
		return nil
	}
	events, err := scheduler.ComputeUpcomingEvents(clk, scheduler.ConvertAPIWindows(plan.Spec.Schedule.OffHours),
		plan.Spec.Schedule.Timezone, exceptions, wakeUpLookahead)
	if err != nil {
		return nil
	}
	for _, ev := range events {
		if ev.Operation == string(v1.ScheduleEventOperationWakeUp) {
			return ptr.To(ev.Time)
		}
	}
	return nil
}

// isInHibernationWindow reports whether clk.Now() falls inside an effective hibernation
// window for plan (ignoring suspension), matching idleState's post-revert auto-suspend
// decision. Returns false when the plan has no off-hours schedule or evaluation fails.
func isInHibernationWindow(clk clock.Clock, plan *hibernatorv1alpha1.HibernatePlan, exceptions []*scheduler.Exception) bool {
	if len(plan.Spec.Schedule.OffHours) == 0 {
		return false
	}
	res, err := scheduler.NewScheduleEvaluator(clk).Evaluate(
		scheduler.ConvertAPIWindows(plan.Spec.Schedule.OffHours),
		plan.Spec.Schedule.Timezone,
		exceptions,
	)
	if err != nil || res == nil {
		return false
	}
	return res.ShouldHibernate
}
