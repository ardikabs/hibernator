/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	sigsyaml "sigs.k8s.io/yaml"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/ownership"
	"github.com/ardikabs/hibernator/internal/api/readiness"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func toV1Ownership(info ownership.Info) v1.OwnershipInfo {
	return v1.OwnershipInfo{
		Source:    v1.OwnershipSource(info.Source),
		Tool:      optString(info.Tool),
		Reference: optString(info.Reference),
		Editable:  info.Editable,
		Reason:    info.Reason,
	}
}

func toV1OwnershipPtr(info ownership.Info) *v1.OwnershipInfo {
	out := toV1Ownership(info)
	return &out
}

func toV1Readiness(r readiness.PlanReadiness) v1.PlanReadiness {
	targets := make([]v1.TargetReadiness, 0, len(r.Targets))
	for _, tr := range r.Targets {
		targets = append(targets, v1.TargetReadiness{
			Target:         tr.Target,
			Executor:       tr.Executor,
			HasRestoreData: tr.HasRestoreData,
			IsLive:         tr.IsLive,
			ResourceCount:  tr.ResourceCount,
			ExcludedKeys:   tr.ExcludedKeys,
			StaleKeys:      tr.StaleKeys,
			CapturedAt:     toTimePtr(tr.CapturedAt),
			CycleId:        optString(tr.CycleID),
			Status:         v1.ReadinessStatus(tr.Status),
			Message:        optString(tr.Message),
		})
	}
	return v1.PlanReadiness{
		Status:  v1.ReadinessStatus(r.Status),
		Summary: r.Summary,
		Targets: targets,
	}
}

func toV1ObjectMetadata(meta metav1.ObjectMeta) v1.ObjectMetadata {
	var createdAt *time.Time
	if !meta.CreationTimestamp.IsZero() {
		t := meta.CreationTimestamp.Time
		createdAt = &t
	}
	var gen *int64
	if meta.Generation != 0 {
		g := meta.Generation
		gen = &g
	}
	return v1.ObjectMetadata{
		Name:            meta.Name,
		Namespace:       meta.Namespace,
		Labels:          maps.Clone(meta.Labels),
		Annotations:     maps.Clone(meta.Annotations),
		CreatedAt:       createdAt,
		Generation:      gen,
		ResourceVersion: optString(meta.ResourceVersion),
	}
}

func toV1Plan(plan *hibernatorv1alpha1.HibernatePlan, rd readiness.PlanReadiness) v1.HibernatePlan {
	own := ownership.Classify(plan)
	yamlStr := renderCleanPlanYAML(plan)
	return v1.HibernatePlan{
		Metadata:  toV1ObjectMetadata(plan.ObjectMeta),
		Spec:      toV1PlanSpec(plan.Spec),
		Status:    toV1PlanStatus(plan.Status),
		Ownership: toV1Ownership(own),
		Readiness: toV1Readiness(rd),
		Yaml:      optString(yamlStr),
		// Wall clock: toV1Plan has no Server. Handlers that hold the server clock (the
		// action endpoint) overwrite this with toV1PlanControls(plan, s.clock.Now()).
		Controls: ptr.To(toV1PlanControls(plan, time.Now())),
	}
}

func toV1PlanSpec(spec hibernatorv1alpha1.HibernatePlanSpec) v1.HibernatePlanSpec {
	var behavior *v1.Behavior
	if spec.Behavior.Mode != "" || spec.Behavior.FailFast || spec.Behavior.Retries != nil {
		b := toV1Behavior(spec.Behavior)
		behavior = &b
	}
	var suspend *bool
	if spec.Suspend {
		suspend = ptr.To(true)
	}
	return v1.HibernatePlanSpec{
		Schedule:  toV1Schedule(spec.Schedule),
		Execution: toV1Execution(spec.Execution),
		Behavior:  behavior,
		Suspend:   suspend,
		Targets:   toV1Targets(spec.Targets),
	}
}

func toV1Schedule(s hibernatorv1alpha1.Schedule) v1.Schedule {
	return v1.Schedule{
		Timezone: s.Timezone,
		OffHours: toV1OffHourWindows(s.OffHours),
	}
}

func toV1OffHourWindows(windows []hibernatorv1alpha1.OffHourWindow) []v1.OffHourWindow {
	out := make([]v1.OffHourWindow, 0, len(windows))
	for _, w := range windows {
		days := make([]v1.DayOfWeek, 0, len(w.DaysOfWeek))
		for _, d := range w.DaysOfWeek {
			days = append(days, v1.DayOfWeek(d))
		}
		out = append(out, v1.OffHourWindow{
			Start:      w.Start,
			End:        w.End,
			DaysOfWeek: days,
		})
	}
	return out
}

func toV1Behavior(b hibernatorv1alpha1.Behavior) v1.Behavior {
	var mode *v1.BehaviorMode
	if b.Mode != "" {
		m := v1.BehaviorMode(b.Mode)
		mode = &m
	}
	var failFast *bool
	if b.FailFast {
		failFast = ptr.To(true)
	}
	return v1.Behavior{
		Mode:     mode,
		Retries:  b.Retries,
		FailFast: failFast, //nolint:staticcheck // deprecated field is still mapped for API compatibility
	}
}

func toV1Execution(e hibernatorv1alpha1.Execution) v1.Execution {
	return v1.Execution{
		Strategy: toV1ExecutionStrategy(e.Strategy),
	}
}

func toV1ExecutionStrategy(st hibernatorv1alpha1.ExecutionStrategy) v1.ExecutionStrategy {
	deps := make([]v1.Dependency, 0, len(st.Dependencies))
	for _, d := range st.Dependencies {
		deps = append(deps, v1.Dependency{From: d.From, To: d.To})
	}
	stages := make([]v1.Stage, 0, len(st.Stages))
	for _, sg := range st.Stages {
		var parallel *bool
		if sg.Parallel {
			parallel = ptr.To(true)
		}
		stages = append(stages, v1.Stage{
			Name:           sg.Name,
			Parallel:       parallel,
			MaxConcurrency: sg.MaxConcurrency,
			Targets:        append([]string(nil), sg.Targets...),
		})
	}
	return v1.ExecutionStrategy{
		Type:           v1.ExecutionStrategyType(st.Type),
		MaxConcurrency: st.MaxConcurrency,
		Dependencies:   deps,
		Stages:         stages,
	}
}

func toV1Targets(targets []hibernatorv1alpha1.Target) []v1.Target {
	out := make([]v1.Target, 0, len(targets))
	for _, t := range targets {
		out = append(out, v1.Target{
			Name: t.Name,
			Type: t.Type,
			ConnectorRef: v1.ConnectorRef{
				Kind:      v1.ConnectorKind(t.ConnectorRef.Kind),
				Name:      t.ConnectorRef.Name,
				Namespace: optString(t.ConnectorRef.Namespace),
			},
			Parameters: toV1Parameters(t.Parameters),
		})
	}
	return out
}

func toV1Parameters(p *hibernatorv1alpha1.Parameters) *v1.TargetParameters {
	if p == nil || len(p.Raw) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(p.Raw, &m); err != nil {
		return nil
	}
	tp := v1.TargetParameters(m)
	return &tp
}

func toV1PlanStatus(st hibernatorv1alpha1.HibernatePlanStatus) v1.HibernatePlanStatus {
	var phase *v1.PlanPhase
	if st.Phase != "" {
		p := v1.PlanPhase(st.Phase)
		phase = &p
	}
	var currentOp *v1.PlanOperation
	if st.CurrentOperation != "" {
		op := v1.PlanOperation(st.CurrentOperation)
		currentOp = &op
	}
	var trigger *v1.OperationTrigger
	if st.OperationTrigger != "" {
		tr := v1.OperationTrigger(st.OperationTrigger)
		trigger = &tr
	}
	var stageIdx *int
	if st.CurrentStageIndex != 0 {
		idx := st.CurrentStageIndex
		stageIdx = &idx
	}
	var retryCount *int32
	if st.RetryCount != 0 {
		rc := st.RetryCount
		retryCount = &rc
	}
	var obsGen *int64
	if st.ObservedGeneration != 0 {
		g := st.ObservedGeneration
		obsGen = &g
	}

	execs := make([]v1.ExecutionStatus, 0, len(st.Executions))
	for _, ex := range st.Executions {
		var attempts *int32
		if ex.Attempts != 0 {
			a := ex.Attempts
			attempts = &a
		}
		// The runner publishes on a channel keyed by the bare execution ID, so clients
		// need it without the execution-id:// scheme the controller stores in logsRef.
		executionID := strings.TrimPrefix(ex.LogsRef, wellknown.ExecutionIDLogPrefix)
		execs = append(execs, v1.ExecutionStatus{
			Target:              ex.Target,
			Executor:            optString(ex.Executor),
			State:               v1.ExecutionState(ex.State),
			StartedAt:           toTimePtr(ex.StartedAt),
			FinishedAt:          toTimePtr(ex.FinishedAt),
			Attempts:            attempts,
			Message:             optString(ex.Message),
			JobRef:              optString(ex.JobRef),
			LogsRef:             optString(ex.LogsRef),
			ExecutionId:         optString(executionID),
			RestoreRef:          optString(ex.RestoreRef),
			ServiceAccountRef:   optString(ex.ServiceAccountRef),
			ConnectorSecretRef:  optString(ex.ConnectorSecretRef),
			RestoreConfigMapRef: optString(ex.RestoreConfigMapRef),
		})
	}

	excRefs := make([]v1.ExceptionReference, 0, len(st.ExceptionReferences))
	for _, er := range st.ExceptionReferences {
		excRefs = append(excRefs, v1.ExceptionReference{
			Name:       er.Name,
			Type:       v1.ExceptionType(er.Type),
			ValidFrom:  er.ValidFrom.Time,
			ValidUntil: er.ValidUntil.Time,
			State:      v1.ExceptionState(er.State),
			AppliedAt:  toTimePtr(er.AppliedAt),
		})
	}

	history := make([]v1.ExecutionCycle, 0, len(st.ExecutionHistory))
	for _, cy := range st.ExecutionHistory {
		history = append(history, v1.ExecutionCycle{
			CycleId:           cy.CycleID,
			ShutdownExecution: toV1OpSummary(cy.ShutdownExecution),
			WakeupExecution:   toV1OpSummary(cy.WakeupExecution),
		})
	}

	var snapshot *v1.PlanSnapshot
	if st.PlanSnapshot != nil {
		b := toV1Behavior(st.PlanSnapshot.Behavior)
		e := toV1Execution(st.PlanSnapshot.Execution)
		snapshot = &v1.PlanSnapshot{
			CycleID:       optString(st.PlanSnapshot.CycleID),
			ExceptionName: optString(st.PlanSnapshot.ExceptionName),
			Targets:       toV1Targets(st.PlanSnapshot.Targets),
			Execution:     &e,
			Behavior:      &b,
		}
	}

	return v1.HibernatePlanStatus{
		CurrentCycleID:           optString(st.CurrentCycleID),
		Phase:                    phase,
		LastTransitionTime:       toTimePtr(st.LastTransitionTime),
		Executions:               execs,
		ObservedGeneration:       obsGen,
		RetryCount:               retryCount,
		LastRetryTime:            toTimePtr(st.LastRetryTime),
		ErrorMessage:             optString(st.ErrorMessage),
		ExceptionReferences:      excRefs,
		AppliedExceptionOverride: optString(st.AppliedExceptionOverride),
		PlanSnapshot:             snapshot,
		CurrentStageIndex:        stageIdx,
		CurrentOperation:         currentOp,
		OperationTrigger:         trigger,
		ExecutionHistory:         history,
	}
}

func toV1OpSummary(sum *hibernatorv1alpha1.ExecutionOperationSummary) *v1.ExecutionOperationSummary {
	if sum == nil {
		return nil
	}
	results := make([]v1.TargetExecutionResult, 0, len(sum.TargetResults))
	for _, tr := range sum.TargetResults {
		results = append(results, v1.TargetExecutionResult{
			Target:      tr.Target,
			State:       v1.ExecutionState(tr.State),
			Attempts:    tr.Attempts,
			ExecutionId: optString(tr.ExecutionID),
			StartedAt:   toTimePtr(tr.StartedAt),
			FinishedAt:  toTimePtr(tr.FinishedAt),
			Message:     optString(tr.Message),
		})
	}
	return &v1.ExecutionOperationSummary{
		Operation:     v1.PlanOperation(sum.Operation),
		StartTime:     sum.StartTime.Time,
		EndTime:       toTimePtr(sum.EndTime),
		TargetResults: results,
		Success:       sum.Success,
		ErrorMessage:  optString(sum.ErrorMessage),
	}
}

func toV1Exception(exc *hibernatorv1alpha1.ScheduleException, now time.Time) v1.ScheduleException {
	own := ownership.Classify(exc)

	// A state the controller has not written yet means the exception is awaiting
	// reconciliation. The ?state=Pending filter already matches it, so report it.
	state := ptr.To(v1.ExceptionState(defaultExceptionState(exc.Status.State)))

	targetOverrides := make([]v1.TargetOverride, 0, len(exc.Spec.TargetOverrides))
	for _, to := range exc.Spec.TargetOverrides {
		var disabled *bool
		if to.Disabled {
			disabled = ptr.To(true)
		}
		targetOverrides = append(targetOverrides, v1.TargetOverride{
			TargetName: to.TargetName,
			Parameters: toV1Parameters(to.Parameters),
			Disabled:   disabled,
		})
	}

	var execOverride *v1.ExecutionOverride
	if exc.Spec.ExecutionOverride != nil {
		eo := &v1.ExecutionOverride{}
		if exc.Spec.ExecutionOverride.Strategy != nil {
			s := toV1ExecutionStrategy(*exc.Spec.ExecutionOverride.Strategy)
			eo.Strategy = &s
		}
		if exc.Spec.ExecutionOverride.Behavior != nil {
			b := toV1Behavior(*exc.Spec.ExecutionOverride.Behavior)
			eo.Behavior = &b
		}
		execOverride = eo
	}

	stale := exc.Status.State == hibernatorv1alpha1.ExceptionStateExpired ||
		(!exc.Spec.ValidUntil.IsZero() && now.After(exc.Spec.ValidUntil.Time))
	expiringSoon := !stale &&
		(exc.Status.State == "" || exc.Status.State == hibernatorv1alpha1.ExceptionStateActive || exc.Status.State == hibernatorv1alpha1.ExceptionStatePending) &&
		!exc.Spec.ValidUntil.IsZero() &&
		exc.Spec.ValidUntil.Sub(now) <= 24*time.Hour

	return v1.ScheduleException{
		Metadata: toV1ObjectMetadata(exc.ObjectMeta),
		Spec: v1.ScheduleExceptionSpec{
			PlanRef: v1.PlanReference{
				Name:      exc.Spec.PlanRef.Name,
				Namespace: optString(exc.Spec.PlanRef.Namespace),
			},
			ValidFrom:         exc.Spec.ValidFrom.Time,
			ValidUntil:        exc.Spec.ValidUntil.Time,
			Type:              v1.ExceptionType(exc.Spec.Type),
			LeadTime:          optString(exc.Spec.LeadTime),
			Windows:           toV1OffHourWindows(exc.Spec.Windows),
			TargetOverrides:   targetOverrides,
			ExecutionOverride: execOverride,
		},
		Status: v1.ScheduleExceptionStatus{
			State:      state,
			AppliedAt:  toTimePtr(exc.Status.AppliedAt),
			ExpiredAt:  toTimePtr(exc.Status.ExpiredAt),
			DetachedAt: toTimePtr(exc.Status.DetachedAt),
			Message:    optString(exc.Status.Message),
		},
		Ownership:    toV1Ownership(own),
		ExpiringSoon: expiringSoon,
		Stale:        stale,
		Yaml:         optString(renderCleanExceptionYAML(exc)),
	}
}

func fromV1PlanSpec(spec v1.HibernatePlanSpec) (hibernatorv1alpha1.HibernatePlanSpec, error) {
	targets, err := fromV1Targets(spec.Targets)
	if err != nil {
		return hibernatorv1alpha1.HibernatePlanSpec{}, err
	}
	var behavior hibernatorv1alpha1.Behavior
	if spec.Behavior != nil {
		behavior = fromV1Behavior(*spec.Behavior)
	}
	return hibernatorv1alpha1.HibernatePlanSpec{
		Schedule: hibernatorv1alpha1.Schedule{
			Timezone: spec.Schedule.Timezone,
			OffHours: fromV1OffHourWindows(spec.Schedule.OffHours),
		},
		Execution: hibernatorv1alpha1.Execution{
			Strategy: fromV1ExecutionStrategy(spec.Execution.Strategy),
		},
		Behavior: behavior,
		Suspend:  ptr.Deref(spec.Suspend, false),
		Targets:  targets,
	}, nil
}

func fromV1ExceptionSpec(spec v1.ScheduleExceptionSpec) (hibernatorv1alpha1.ScheduleExceptionSpec, error) {
	overrides := make([]hibernatorv1alpha1.TargetOverride, 0, len(spec.TargetOverrides))
	for _, to := range spec.TargetOverrides {
		params, err := fromV1Parameters(to.Parameters)
		if err != nil {
			return hibernatorv1alpha1.ScheduleExceptionSpec{}, fmt.Errorf("targetOverride %q parameters: %w", to.TargetName, err)
		}
		overrides = append(overrides, hibernatorv1alpha1.TargetOverride{
			TargetName: to.TargetName,
			Parameters: params,
			Disabled:   ptr.Deref(to.Disabled, false),
		})
	}

	var execOverride *hibernatorv1alpha1.ExecutionOverride
	if spec.ExecutionOverride != nil {
		eo := &hibernatorv1alpha1.ExecutionOverride{}
		if spec.ExecutionOverride.Strategy != nil {
			s := fromV1ExecutionStrategy(*spec.ExecutionOverride.Strategy)
			eo.Strategy = &s
		}
		if spec.ExecutionOverride.Behavior != nil {
			b := fromV1Behavior(*spec.ExecutionOverride.Behavior)
			eo.Behavior = &b
		}
		execOverride = eo
	}

	return hibernatorv1alpha1.ScheduleExceptionSpec{
		PlanRef: hibernatorv1alpha1.PlanReference{
			Name:      spec.PlanRef.Name,
			Namespace: ptr.Deref(spec.PlanRef.Namespace, ""),
		},
		ValidFrom:         metav1.NewTime(spec.ValidFrom),
		ValidUntil:        metav1.NewTime(spec.ValidUntil),
		Type:              hibernatorv1alpha1.ExceptionType(spec.Type),
		LeadTime:          ptr.Deref(spec.LeadTime, ""),
		Windows:           fromV1OffHourWindows(spec.Windows),
		TargetOverrides:   overrides,
		ExecutionOverride: execOverride,
	}, nil
}

func fromV1OffHourWindows(windows []v1.OffHourWindow) []hibernatorv1alpha1.OffHourWindow {
	out := make([]hibernatorv1alpha1.OffHourWindow, 0, len(windows))
	for _, w := range windows {
		days := make([]string, 0, len(w.DaysOfWeek))
		for _, d := range w.DaysOfWeek {
			days = append(days, string(d))
		}
		out = append(out, hibernatorv1alpha1.OffHourWindow{
			Start:      w.Start,
			End:        w.End,
			DaysOfWeek: days,
		})
	}
	return out
}

func fromV1Behavior(b v1.Behavior) hibernatorv1alpha1.Behavior {
	var mode hibernatorv1alpha1.BehaviorMode
	if b.Mode != nil {
		mode = hibernatorv1alpha1.BehaviorMode(*b.Mode)
	}
	return hibernatorv1alpha1.Behavior{
		Mode:     mode,
		FailFast: ptr.Deref(b.FailFast, false), //nolint:staticcheck // deprecated field is still mapped for API compatibility
		Retries:  b.Retries,
	}
}

func fromV1ExecutionStrategy(st v1.ExecutionStrategy) hibernatorv1alpha1.ExecutionStrategy {
	deps := make([]hibernatorv1alpha1.Dependency, 0, len(st.Dependencies))
	for _, d := range st.Dependencies {
		deps = append(deps, hibernatorv1alpha1.Dependency{From: d.From, To: d.To})
	}
	stages := make([]hibernatorv1alpha1.Stage, 0, len(st.Stages))
	for _, sg := range st.Stages {
		stages = append(stages, hibernatorv1alpha1.Stage{
			Name:           sg.Name,
			Parallel:       ptr.Deref(sg.Parallel, false),
			MaxConcurrency: sg.MaxConcurrency,
			Targets:        append([]string(nil), sg.Targets...),
		})
	}
	return hibernatorv1alpha1.ExecutionStrategy{
		Type:           hibernatorv1alpha1.ExecutionStrategyType(st.Type),
		MaxConcurrency: st.MaxConcurrency,
		Dependencies:   deps,
		Stages:         stages,
	}
}

func fromV1Targets(targets []v1.Target) ([]hibernatorv1alpha1.Target, error) {
	out := make([]hibernatorv1alpha1.Target, 0, len(targets))
	for _, t := range targets {
		params, err := fromV1Parameters(t.Parameters)
		if err != nil {
			return nil, fmt.Errorf("target %q parameters: %w", t.Name, err)
		}
		out = append(out, hibernatorv1alpha1.Target{
			Name: t.Name,
			Type: t.Type,
			ConnectorRef: hibernatorv1alpha1.ConnectorRef{
				Kind:      string(t.ConnectorRef.Kind),
				Name:      t.ConnectorRef.Name,
				Namespace: ptr.Deref(t.ConnectorRef.Namespace, ""),
			},
			Parameters: params,
		})
	}
	return out, nil
}

func fromV1Parameters(p *v1.TargetParameters) (*hibernatorv1alpha1.Parameters, error) {
	if p == nil || len(*p) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(*p)
	if err != nil {
		return nil, err
	}
	return &hibernatorv1alpha1.Parameters{Raw: raw}, nil
}

func toV1TimelineSegments(segs []scheduler.TimelineSegment) []v1.TimelineSegment {
	out := make([]v1.TimelineSegment, 0, len(segs))
	for _, seg := range segs {
		out = append(out, v1.TimelineSegment{
			Start:          seg.Start,
			End:            seg.End,
			EffectiveState: v1.TimelineEffectiveState(seg.EffectiveState),
			Layer:          v1.TimelineLayer(seg.Layer),
			Cause:          seg.Cause,
			ExceptionName:  optString(seg.ExceptionName),
		})
	}
	return out
}

func toV1ExecutorAccess(items []hibernatorv1alpha1.ExecutorAccess) []v1.ExecutorAccess {
	if len(items) == 0 {
		return nil
	}
	out := make([]v1.ExecutorAccess, 0, len(items))
	for _, item := range items {
		var ver *v1.ExecutorVerification
		if item.Verification != "" {
			v := v1.ExecutorVerification(item.Verification)
			ver = &v
		}
		out = append(out, v1.ExecutorAccess{
			Type:         item.Type,
			Allowed:      item.Allowed,
			Reason:       optString(item.Reason),
			Message:      optString(item.Message),
			Verification: ver,
		})
	}
	return out
}

func renderCleanPlanYAML(plan *hibernatorv1alpha1.HibernatePlan) string {
	clean := &hibernatorv1alpha1.HibernatePlan{
		TypeMeta: metav1.TypeMeta{
			APIVersion: hibernatorv1alpha1.GroupVersion.String(),
			Kind:       "HibernatePlan",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:        plan.Name,
			Namespace:   plan.Namespace,
			Labels:      maps.Clone(plan.Labels),
			Annotations: maps.Clone(plan.Annotations),
		},
		Spec: *plan.Spec.DeepCopy(),
	}
	b, err := sigsyaml.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(b)
}

func renderCleanExceptionYAML(exc *hibernatorv1alpha1.ScheduleException) string {
	clean := &hibernatorv1alpha1.ScheduleException{
		TypeMeta: metav1.TypeMeta{
			APIVersion: hibernatorv1alpha1.GroupVersion.String(),
			Kind:       "ScheduleException",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:        exc.Name,
			Namespace:   exc.Namespace,
			Labels:      maps.Clone(exc.Labels),
			Annotations: maps.Clone(exc.Annotations),
		},
		Spec: *exc.Spec.DeepCopy(),
	}
	b, err := sigsyaml.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(b)
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toTimePtr(t *metav1.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	v := t.Time
	return &v
}
