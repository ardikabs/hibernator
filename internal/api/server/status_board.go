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
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const statusBoardCacheKey = "status-board:raw"

type rawStatusBoardSnapshot struct {
	Plans      []hibernatorv1alpha1.HibernatePlan     `json:"plans"`
	Exceptions []hibernatorv1alpha1.ScheduleException `json:"exceptions"`
	ConfigMaps map[string]corev1.ConfigMap            `json:"configMaps"`
	// PlanCosts holds pre-computed, tenant-independent per-plan cost summaries
	// keyed by "<namespace>/<name>". Casbin filtering and fleet aggregation still
	// run per request over authorized plans only.
	PlanCosts map[string]*cost.PlanSummary `json:"planCosts,omitempty"`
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

	excByPlan := indexExceptionsByPlan(snap.Exceptions)
	now := s.clock.Now().UTC()

	var summary v1.FleetSummary
	nsSet := make(map[string]struct{})
	teamSet := make(map[string]struct{})
	envSet := make(map[string]struct{})
	connSet := make(map[string]struct{})
	execSet := make(map[string]struct{})
	phaseSet := make(map[v1.PlanPhase]struct{})
	fleetCost := cost.FleetSummary{
		Currency:      "USD",
		DefaultRegion: cost.DefaultBaselineRegion,
	}
	var fleetHourly, fleetMonthly float64

	searchNeedle := ""
	if params.Search != nil {
		searchNeedle = strings.ToLower(strings.TrimSpace(*params.Search))
	}

	type statusBoardCandidate struct {
		plan     *hibernatorv1alpha1.HibernatePlan
		planExcs []hibernatorv1alpha1.ScheduleException
		phase    v1.PlanPhase
		team     string
		env      string
	}

	filtered := make([]statusBoardCandidate, 0, len(authorizedPlans))
	for i := range authorizedPlans {
		plan := &authorizedPlans[i]
		phase := effectivePlanPhase(plan)
		availableNow := phase == v1.PlanPhaseActive
		team := planTeam(plan.Labels)
		env := planEnv(plan.Labels)

		// Pre-filter summary and facets reflect all RBAC-authorized plans.
		accumulatePlanSummary(&summary, phase, availableNow)
		if plan.Namespace != "" {
			nsSet[plan.Namespace] = struct{}{}
		}
		if team != "" {
			teamSet[team] = struct{}{}
		}
		if env != "" {
			envSet[env] = struct{}{}
		}
		phaseSet[phase] = struct{}{}
		for _, t := range plan.Spec.Targets {
			if t.Type != "" {
				execSet[t.Type] = struct{}{}
			}
			if t.ConnectorRef.Name != "" {
				connSet[t.ConnectorRef.Name] = struct{}{}
			}
		}

		fleetCost.TotalPlans++
		if pc := snap.PlanCosts[plan.Namespace+"/"+plan.Name]; pc != nil {
			if pc.PricingPartial {
				fleetCost.PricingPartial = true
			}
			if pc.EstimatedTargets > 0 && pc.HourlySavingsUSD > 0 {
				fleetCost.EstimatedPlans++
				fleetHourly += pc.HourlySavingsUSD
				fleetMonthly += pc.ProjectedMonthlyUSD
			}
		}

		if !matchesStatusBoardPlanFilter(plan, phase, availableNow, team, env, params) {
			continue
		}

		planExcs := excByPlan[plan.Namespace+"/"+plan.Name]
		if searchNeedle != "" {
			own := ownership.Classify(plan)
			controls := toV1PlanControls(plan, now)
			activeExcSummaries, _ := summarizeActivePlanExceptions(plan, planExcs, now)
			cause, reason := derivePlanCauseAndReason(plan, controls.Suspended, activeExcSummaries)
			if !matchesStatusBoardSearch(plan, phase, team, env, cause, reason, own.Reference, activeExcSummaries, searchNeedle) {
				continue
			}
		}

		filtered = append(filtered, statusBoardCandidate{
			plan:     plan,
			planExcs: planExcs,
			phase:    phase,
			team:     team,
			env:      env,
		})
	}

	groupBy := v1.StatusBoardGroupByNone
	if params.GroupBy != nil {
		groupBy = *params.GroupBy
	}
	sort.Slice(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		if cmp := compareStatusBoardGroupKeys(groupBy, a.team, b.team, a.env, b.env, a.phase, b.phase); cmp != 0 {
			return cmp < 0
		}
		if a.plan.Namespace != b.plan.Namespace {
			return a.plan.Namespace < b.plan.Namespace
		}
		return a.plan.Name < b.plan.Name
	})

	start, end, pageInfo := resolvePageBounds(params.Limit, params.Offset, len(filtered))
	page := filtered[start:end]

	items := make([]v1.StatusBoardItem, 0, len(page))
	for _, cand := range page {
		var cm *corev1.ConfigMap
		if existing, found := snap.ConfigMaps[cand.plan.Namespace+"/"+restore.GetRestoreConfigMap(cand.plan.Name)]; found {
			cmCopy := existing
			cm = &cmCopy
		}
		items = append(items, s.buildStatusBoardItem(cand.plan, cand.planExcs, cm, snap.PlanCosts[cand.plan.Namespace+"/"+cand.plan.Name], now))
	}

	phases := make([]v1.PlanPhase, 0, len(phaseSet))
	for p := range phaseSet {
		phases = append(phases, p)
	}
	sort.Slice(phases, func(i, j int) bool {
		return string(phases[i]) < string(phases[j])
	})

	if s.costProjector != nil {
		fleetCost.Currency = s.costProjector.Currency()
		fleetCost.DefaultRegion = s.costProjector.DefaultRegion()
	}
	fleetCost.HourlySavingsUSD = roundCostFloat(fleetHourly, 4)
	fleetCost.ProjectedMonthlyUSD = roundCostFloat(fleetMonthly, 2)
	summary.CostProjection = toV1FleetCostSummary(fleetCost)

	writeJSON(w, http.StatusOK, v1.StatusBoardResponse{
		GeneratedAt: now,
		Items:       items,
		Summary:     summary,
		Pagination:  pageInfo,
		Facets: v1.StatusBoardFacets{
			Namespaces: sortedKeys(nsSet),
			Teams:      sortedKeys(teamSet),
			Envs:       sortedKeys(envSet),
			Connectors: sortedKeys(connSet),
			Executors:  sortedKeys(execSet),
			Phases:     phases,
		},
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

	var cps hibernatorv1alpha1.CloudProviderList
	if err := s.client.List(ctx, &cps); err != nil {
		return nil, fmt.Errorf("list CloudProviders: %w", err)
	}
	cpRegions := make(map[string]string, len(cps.Items))
	for i := range cps.Items {
		cp := &cps.Items[i]
		if cp.Spec.AWS != nil && cp.Spec.AWS.Region != "" {
			cpRegions[cp.Namespace+"/"+cp.Name] = cp.Spec.AWS.Region
		}
	}

	var k8sClusters hibernatorv1alpha1.K8SClusterList
	if err := s.client.List(ctx, &k8sClusters); err != nil {
		return nil, fmt.Errorf("list K8SClusters: %w", err)
	}
	k8sRefs := make(map[string]cost.K8SClusterRegionRef, len(k8sClusters.Items))
	for i := range k8sClusters.Items {
		cluster := &k8sClusters.Items[i]
		ref := cost.K8SClusterRegionFromCRD(cluster)
		if ref.Region != "" || ref.ProviderRefName != "" {
			k8sRefs[cluster.Namespace+"/"+cluster.Name] = ref
		}
	}

	connectors := cost.ConnectorLookup{
		CloudProviderRegions: cpRegions,
		K8SClusters:          k8sRefs,
	}

	var planCosts map[string]*cost.PlanSummary
	if s.costProjector != nil && len(plans.Items) > 0 {
		planCosts = make(map[string]*cost.PlanSummary, len(plans.Items))
		now := s.clock.Now().UTC()
		for i := range plans.Items {
			plan := &plans.Items[i]
			var cm *corev1.ConfigMap
			if existing, found := cmMap[plan.Namespace+"/"+restore.GetRestoreConfigMap(plan.Name)]; found {
				cmCopy := existing
				cm = &cmCopy
			}
			if summary := s.costProjector.ProjectPlanSummary(plan, cm, connectors, now); summary != nil {
				planCosts[plan.Namespace+"/"+plan.Name] = summary
			}
		}
	}

	snap := &rawStatusBoardSnapshot{
		Plans:      plans.Items,
		Exceptions: exceptions.Items,
		ConfigMaps: cmMap,
		PlanCosts:  planCosts,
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
	planCost *cost.PlanSummary,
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
	if len(plan.Spec.Schedule.OffHours) > 0 {
		controls.InHibernationWindow = ptr.To(isInHibernationWindow(s.clock, plan, schedExcs))
	}
	cause, reason := derivePlanCauseAndReason(plan, controls.Suspended, activeExcSummaries)

	nextEvent := s.computePlanNextEvent(plan, controls.Suspended, schedExcs)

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

	costSummary := toV1PlanCostSummary(planCost)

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
		CostSummary:        costSummary,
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

func effectivePlanPhase(plan *hibernatorv1alpha1.HibernatePlan) v1.PlanPhase {
	phase := v1.PlanPhase(plan.Status.Phase)
	if phase == "" {
		return v1.PlanPhasePending
	}
	return phase
}

func matchesStatusBoardPlanFilter(
	plan *hibernatorv1alpha1.HibernatePlan,
	phase v1.PlanPhase,
	availableNow bool,
	team string,
	env string,
	params v1.GetStatusBoardParams,
) bool {
	if params.Namespace != nil && *params.Namespace != "" && plan.Namespace != *params.Namespace {
		return false
	}
	if params.Phase != nil && *params.Phase != "" && phase != *params.Phase {
		return false
	}
	if params.AvailableNow != nil && *params.AvailableNow && !availableNow {
		return false
	}
	if params.Team != nil && *params.Team != "" && team != *params.Team {
		return false
	}
	if params.Env != nil && *params.Env != "" && env != *params.Env {
		return false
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

func matchesStatusBoardFilter(plan *hibernatorv1alpha1.HibernatePlan, item v1.StatusBoardItem, params v1.GetStatusBoardParams) bool {
	return matchesStatusBoardPlanFilter(plan, item.Phase, item.AvailableNow, planTeam(plan.Labels), planEnv(plan.Labels), params)
}

func matchesStatusBoardSearch(
	plan *hibernatorv1alpha1.HibernatePlan,
	phase v1.PlanPhase,
	team string,
	env string,
	cause string,
	reason string,
	ownershipRef string,
	activeExceptions []v1.ActiveExceptionSummary,
	needle string,
) bool {
	if containsFold(plan.Name, needle) ||
		containsFold(plan.Namespace, needle) ||
		containsFold(string(phase), needle) ||
		containsFold(cause, needle) ||
		containsFold(reason, needle) ||
		containsFold(plan.Spec.Schedule.Timezone, needle) ||
		containsFold(team, needle) ||
		containsFold(env, needle) ||
		containsFold(ownershipRef, needle) {
		return true
	}
	for _, t := range plan.Spec.Targets {
		if containsFold(t.Name, needle) ||
			containsFold(t.Type, needle) ||
			containsFold(t.ConnectorRef.Name, needle) {
			return true
		}
	}
	for _, exc := range activeExceptions {
		if containsFold(exc.Name, needle) {
			return true
		}
	}
	return false
}

// compareGroupLabel orders non-empty labels alphabetically and places empty or
// "Unassigned" values last, matching groupStatusBoardItems in the UI.
func compareGroupLabel(a, b string) int {
	aUnassigned := a == "" || a == "Unassigned"
	bUnassigned := b == "" || b == "Unassigned"
	if aUnassigned && bUnassigned {
		return 0
	}
	if aUnassigned {
		return 1
	}
	if bUnassigned {
		return -1
	}
	return strings.Compare(a, b)
}

func compareStatusBoardGroupKeys(groupBy v1.StatusBoardGroupBy, teamA, teamB, envA, envB string, phaseA, phaseB v1.PlanPhase) int {
	switch groupBy {
	case v1.StatusBoardGroupByTeam:
		return compareGroupLabel(teamA, teamB)
	case v1.StatusBoardGroupByEnv:
		return compareGroupLabel(envA, envB)
	case v1.StatusBoardGroupByPhase:
		return strings.Compare(string(phaseA), string(phaseB))
	default:
		return 0
	}
}

func accumulatePlanSummary(summary *v1.FleetSummary, phase v1.PlanPhase, availableNow bool) {
	summary.Total++
	if availableNow {
		summary.AvailableNow++
	}
	switch phase {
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

// computePlanNextEvent calculates the next scheduled hibernate/wakeup transition
// for an unsuspended plan, honouring its exceptions. Returns nil when the plan is
// suspended or has no off-hours windows.
func (s *Server) computePlanNextEvent(
	plan *hibernatorv1alpha1.HibernatePlan,
	suspended bool,
	schedExcs []*scheduler.Exception,
) *v1.NextScheduleEvent {
	if suspended || len(plan.Spec.Schedule.OffHours) == 0 {
		return nil
	}
	ev, err := scheduler.ComputeNextEvent(s.clock, plan.Spec.Schedule, schedExcs)
	if err != nil || ev == nil {
		return nil
	}
	evCause, evExcName := s.deriveEventCause(plan, ev.Time, schedExcs)
	return &v1.NextScheduleEvent{
		Time:          ev.Time,
		Operation:     v1.ScheduleEventOperation(ev.Operation),
		InSeconds:     int64(ev.In.Seconds()),
		Cause:         optString(evCause),
		ExceptionName: optString(evExcName),
	}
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
