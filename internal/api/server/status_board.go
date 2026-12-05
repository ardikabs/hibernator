/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	"github.com/ardikabs/hibernator/internal/api/ownership"
	"github.com/ardikabs/hibernator/internal/api/readiness"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const statusBoardCacheKey = "status-board:raw"

type rawStatusBoardSnapshot struct {
	Plans      []hibernatorv1alpha1.HibernatePlan     `json:"plans"`
	Exceptions []hibernatorv1alpha1.ScheduleException `json:"exceptions"`
	ConfigMaps map[string]corev1.ConfigMap            `json:"configMaps"`
}

// GetStatusBoard returns the fleet-wide environment status board (F1).
// Only unfiltered snapshots are cached by epoch; Casbin scoping and query filters
// are always applied per request.
func (s *Server) GetStatusBoard(w http.ResponseWriter, r *http.Request, params v1.GetStatusBoardParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	snap, err := s.loadStatusBoardSnapshot(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "status_board_failed", err.Error(), nil)
		return
	}

	authorizedPlans := auth.FilterAuthorized(s.enforcer, principal, auth.ResourceStatusBoard, auth.ActionGet, snap.Plans, func(p hibernatorv1alpha1.HibernatePlan) string {
		return p.Namespace + "/" + p.Name
	})

	sort.Slice(authorizedPlans, func(i, j int) bool {
		if authorizedPlans[i].Namespace == authorizedPlans[j].Namespace {
			return authorizedPlans[i].Name < authorizedPlans[j].Name
		}
		return authorizedPlans[i].Namespace < authorizedPlans[j].Namespace
	})

	excByPlan := indexExceptionsByPlan(snap.Exceptions)
	now := s.clock.Now().UTC()

	items := make([]v1.StatusBoardItem, 0, len(authorizedPlans))
	var summary v1.FleetSummary

	for i := range authorizedPlans {
		plan := &authorizedPlans[i]
		planExcs := excByPlan[plan.Namespace+"/"+plan.Name]
		var cm *corev1.ConfigMap
		if existing, found := snap.ConfigMaps[plan.Namespace+"/"+restore.GetRestoreConfigMap(plan.Name)]; found {
			cmCopy := existing
			cm = &cmCopy
		}

		item := s.buildStatusBoardItem(plan, planExcs, cm, now)
		if !matchesStatusBoardFilter(plan, item, params) {
			continue
		}

		items = append(items, item)
		accumulateSummary(&summary, item)
	}

	writeJSON(w, http.StatusOK, v1.StatusBoardResponse{
		GeneratedAt: now,
		Items:       items,
		Summary:     summary,
	})
}

func (s *Server) loadStatusBoardSnapshot(ctx context.Context) (*rawStatusBoardSnapshot, error) {
	// The cache only saves work, so every failure below falls through to a live
	// read. They are logged at debug level because a Valkey outage would
	// otherwise log on every request; healthz is what reports it.
	raw, hit, getErr := s.cache.Get(ctx, statusBoardCacheKey)
	if getErr != nil {
		s.log.V(1).Info("status board cache read failed; reading live state", "error", getErr.Error())
	}
	if getErr == nil && hit {
		var snap rawStatusBoardSnapshot
		unmarshalErr := json.Unmarshal(raw, &snap)
		if unmarshalErr == nil {
			return &snap, nil
		}
		s.log.V(1).Info("discarding undecodable cached status board", "error", unmarshalErr.Error())
	}

	// Read the epoch before listing: a watcher bump that lands mid-list must
	// leave this snapshot under the old epoch, where readers no longer look.
	epoch, epochErr := s.cache.Epoch(ctx)
	if epochErr != nil {
		s.log.V(1).Info("view cache epoch unavailable; not caching the status board", "error", epochErr.Error())
	}

	var plans hibernatorv1alpha1.HibernatePlanList
	if err := s.client.List(ctx, &plans); err != nil {
		return nil, fmt.Errorf("list HibernatePlans: %w", err)
	}

	var exceptions hibernatorv1alpha1.ScheduleExceptionList
	if err := s.client.List(ctx, &exceptions); err != nil {
		return nil, fmt.Errorf("list ScheduleExceptions: %w", err)
	}

	// Only restore ConfigMaps feed readiness; anything else (kube-system,
	// app config, the RBAC policy) must not be copied into the shared cache.
	var cms corev1.ConfigMapList
	if err := s.client.List(ctx, &cms, client.HasLabels{wellknown.LabelPlan}); err != nil {
		return nil, fmt.Errorf("list restore ConfigMaps: %w", err)
	}

	cmMap := make(map[string]corev1.ConfigMap, len(cms.Items))
	for i := range cms.Items {
		cm := cms.Items[i]
		cmMap[cm.Namespace+"/"+cm.Name] = cm
	}

	snap := &rawStatusBoardSnapshot{
		Plans:      plans.Items,
		Exceptions: exceptions.Items,
		ConfigMaps: cmMap,
	}

	if epochErr == nil {
		encoded, err := json.Marshal(snap)
		if err == nil {
			err = s.cache.SetForEpoch(ctx, epoch, statusBoardCacheKey, encoded, 30*time.Second)
		}
		if err != nil {
			s.log.V(1).Info("failed to cache status board", "error", err.Error())
		}
	}

	return snap, nil
}

func (s *Server) buildStatusBoardItem(
	plan *hibernatorv1alpha1.HibernatePlan,
	exceptions []hibernatorv1alpha1.ScheduleException,
	cm *corev1.ConfigMap,
	now time.Time,
) v1.StatusBoardItem {
	phase := v1.PlanPhase(plan.Status.Phase)
	if phase == "" {
		phase = v1.PlanPhasePending
	}
	availableNow := phase == v1.PlanPhaseActive

	rd := readiness.Summarize(plan, cm)
	own := ownership.Classify(plan)

	execByTarget := make(map[string]hibernatorv1alpha1.ExecutionStatus, len(plan.Status.Executions))
	for _, ex := range plan.Status.Executions {
		execByTarget[ex.Target] = ex
	}
	readinessByTarget := make(map[string]readiness.TargetReadiness, len(rd.Targets))
	for _, tr := range rd.Targets {
		readinessByTarget[tr.Target] = tr
	}

	targets := make([]v1.StatusBoardTarget, 0, len(plan.Spec.Targets))
	for _, t := range plan.Spec.Targets {
		sbt := v1.StatusBoardTarget{
			Name:     t.Name,
			Executor: t.Type,
			Connector: v1.ConnectorRef{
				Kind:      v1.ConnectorKind(t.ConnectorRef.Kind),
				Name:      t.ConnectorRef.Name,
				Namespace: optString(t.ConnectorRef.Namespace),
			},
		}
		if ex, ok := execByTarget[t.Name]; ok {
			st := v1.ExecutionState(ex.State)
			sbt.State = &st
			if ex.Attempts != 0 {
				a := ex.Attempts
				sbt.Attempts = &a
			}
			sbt.Message = optString(ex.Message)
			sbt.StartedAt = toTimePtr(ex.StartedAt)
			sbt.FinishedAt = toTimePtr(ex.FinishedAt)
		}
		if tr, ok := readinessByTarget[t.Name]; ok {
			v1tr := toV1Readiness(readiness.PlanReadiness{Targets: []readiness.TargetReadiness{tr}}).Targets[0]
			sbt.Readiness = &v1tr
		}
		targets = append(targets, sbt)
	}

	activeExcSummaries, schedExcs := summarizeActivePlanExceptions(plan, exceptions, now)
	controls := toV1PlanControls(plan, now)
	controls.NextWakeUp = nextScheduledWakeUp(s.clock, plan, schedExcs)
	cause, reason := derivePlanCauseAndReason(plan, controls.Suspended, activeExcSummaries)

	var nextEvent *v1.NextScheduleEvent
	if !controls.Suspended && len(plan.Spec.Schedule.OffHours) > 0 {
		if ev, err := scheduler.ComputeNextEvent(s.clock, plan.Spec.Schedule, schedExcs); err == nil && ev != nil {
			evCause, evExcName := s.deriveEventCause(plan, ev.Time, schedExcs)
			nextEvent = &v1.NextScheduleEvent{
				Time:          ev.Time,
				Operation:     v1.ScheduleEventOperation(ev.Operation),
				InSeconds:     int64(ev.In.Seconds()),
				Cause:         optString(evCause),
				ExceptionName: optString(evExcName),
			}
		}
	}

	var currentOp *v1.PlanOperation
	if plan.Status.CurrentOperation != "" {
		op := v1.PlanOperation(plan.Status.CurrentOperation)
		currentOp = &op
	}
	var trigger *v1.OperationTrigger
	if plan.Status.OperationTrigger != "" {
		tr := v1.OperationTrigger(plan.Status.OperationTrigger)
		trigger = &tr
	}

	return v1.StatusBoardItem{
		Namespace:          plan.Namespace,
		Name:               plan.Name,
		Phase:              phase,
		AvailableNow:       availableNow,
		Suspend:            plan.Spec.Suspend,
		Timezone:           plan.Spec.Schedule.Timezone,
		Cause:              cause,
		Reason:             optString(reason),
		CurrentOperation:   currentOp,
		OperationTrigger:   trigger,
		CurrentCycleID:     optString(plan.Status.CurrentCycleID),
		ErrorMessage:       optString(plan.Status.ErrorMessage),
		LastTransitionTime: toTimePtr(plan.Status.LastTransitionTime),
		Labels:             maps.Clone(plan.Labels),
		Ownership:          toV1Ownership(own),
		Controls:           &controls,
		Readiness:          toV1Readiness(rd),
		ActiveExceptions:   activeExcSummaries,
		NextEvent:          nextEvent,
		Targets:            targets,
	}
}

// planTeam returns the team a plan belongs to. app.kubernetes.io/part-of is
// deliberately not consulted: D11 stamps it with "hibernator" on every plan the
// UI creates, so it would put every unlabeled plan on a "hibernator" team.
// The UI reads the same keys in the same order in getTeamLabel.
func planTeam(labels map[string]string) string {
	if team := labels[wellknown.LabelTeam]; team != "" {
		return team
	}
	return labels["team"]
}

// planEnv returns the environment a plan belongs to, trying the
// hibernator.ardikabs.com/env, env and environment labels in that order. The UI
// reads the same keys in the same order in getEnvLabel.
func planEnv(labels map[string]string) string {
	for _, key := range []string{wellknown.LabelEnv, "env", "environment"} {
		if env := labels[key]; env != "" {
			return env
		}
	}
	return ""
}

func matchesStatusBoardFilter(plan *hibernatorv1alpha1.HibernatePlan, item v1.StatusBoardItem, params v1.GetStatusBoardParams) bool {
	if params.Namespace != nil && *params.Namespace != "" && item.Namespace != *params.Namespace {
		return false
	}
	if params.Phase != nil && *params.Phase != "" && item.Phase != *params.Phase {
		return false
	}
	if params.AvailableNow != nil && *params.AvailableNow && !item.AvailableNow {
		return false
	}
	if params.Team != nil && *params.Team != "" && planTeam(plan.Labels) != *params.Team {
		return false
	}
	if params.Env != nil && *params.Env != "" {
		if planEnv(plan.Labels) != *params.Env {
			return false
		}
	}
	if params.Connector != nil && *params.Connector != "" {
		matched := false
		for _, t := range plan.Spec.Targets {
			if t.ConnectorRef.Name == *params.Connector {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if params.Executor != nil && *params.Executor != "" {
		matched := false
		for _, t := range plan.Spec.Targets {
			if strings.EqualFold(t.Type, *params.Executor) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func accumulateSummary(summary *v1.FleetSummary, item v1.StatusBoardItem) {
	summary.Total++
	if item.AvailableNow {
		summary.AvailableNow++
	}
	switch item.Phase {
	case v1.PlanPhaseActive:
		summary.Active++
	case v1.PlanPhaseHibernating:
		summary.Hibernating++
	case v1.PlanPhaseHibernated:
		summary.Hibernated++
	case v1.PlanPhaseWakingUp:
		summary.WakingUp++
	case v1.PlanPhaseSuspended:
		summary.Suspended++
	case v1.PlanPhaseError:
		summary.Error++
	case v1.PlanPhasePending:
		summary.Pending++
	}
}

func summarizeActivePlanExceptions(
	plan *hibernatorv1alpha1.HibernatePlan,
	exceptions []hibernatorv1alpha1.ScheduleException,
	now time.Time,
) ([]v1.ActiveExceptionSummary, []*scheduler.Exception) {
	var summaries []v1.ActiveExceptionSummary
	var schedExcs []*scheduler.Exception

	for _, exc := range exceptions {
		if exc.Status.State == hibernatorv1alpha1.ExceptionStateDetached ||
			exc.Status.State == hibernatorv1alpha1.ExceptionStateExpired {
			continue
		}
		if !exc.Spec.ValidUntil.IsZero() && now.After(exc.Spec.ValidUntil.Time) {
			continue
		}
		applied := plan.Status.AppliedExceptionOverride == exc.Name
		if !now.Before(exc.Spec.ValidFrom.Time) || exc.Status.State == hibernatorv1alpha1.ExceptionStateActive {
			summaries = append(summaries, v1.ActiveExceptionSummary{
				Name:            exc.Name,
				Type:            v1.ExceptionType(exc.Spec.Type),
				State:           v1.ExceptionState(defaultExceptionState(exc.Status.State)),
				ValidFrom:       exc.Spec.ValidFrom.Time,
				ValidUntil:      exc.Spec.ValidUntil.Time,
				AppliedOverride: ptr.To(applied),
			})
		}
		schedExcs = append(schedExcs, scheduler.ConvertAPIException(exc))
	}

	return summaries, schedExcs
}

// defaultExceptionState reports an exception the controller has not reconciled
// yet (empty status.state) as Pending, which is what it will become.
func defaultExceptionState(st hibernatorv1alpha1.ExceptionState) hibernatorv1alpha1.ExceptionState {
	if st == "" {
		return hibernatorv1alpha1.ExceptionStatePending
	}
	return st
}

// suspended is the plan's effective suspension (spec.suspend or a future suspend-until).
func derivePlanCauseAndReason(plan *hibernatorv1alpha1.HibernatePlan, suspended bool, active []v1.ActiveExceptionSummary) (string, string) {
	if plan.Status.Phase == hibernatorv1alpha1.PhaseError && plan.Status.ErrorMessage != "" {
		return plan.Status.ErrorMessage, "Error"
	}
	if suspended || plan.Status.Phase == hibernatorv1alpha1.PhaseSuspended {
		return "plan suspended", "Suspended"
	}
	if plan.Status.AppliedExceptionOverride != "" {
		return fmt.Sprintf("exception override: %s", plan.Status.AppliedExceptionOverride), "Exception"
	}
	if len(active) > 0 {
		return fmt.Sprintf("%s exception: %s", active[0].Type, active[0].Name), "Exception"
	}
	if plan.Status.OperationTrigger != "" && plan.Status.OperationTrigger != hibernatorv1alpha1.TriggerSchedule {
		return fmt.Sprintf("manual trigger: %s", plan.Status.OperationTrigger), string(plan.Status.OperationTrigger)
	}
	return "base schedule", "Schedule"
}

func indexExceptionsByPlan(exceptions []hibernatorv1alpha1.ScheduleException) map[string][]hibernatorv1alpha1.ScheduleException {
	grouped := make(map[string][]hibernatorv1alpha1.ScheduleException)
	for _, exc := range exceptions {
		ns := exc.Spec.PlanRef.Namespace
		if ns == "" {
			ns = exc.Namespace
		}
		key := ns + "/" + exc.Spec.PlanRef.Name
		grouped[key] = append(grouped[key], exc)
	}
	return grouped
}
