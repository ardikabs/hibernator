/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/notification"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/samber/lo"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	costProjectionDisclaimer  = "Best-effort compute estimate using AWS Price List (On-Demand) and Spot Advisor discounts where available."
	costRealizationDisclaimer = "Best-effort compute estimate using AWS Price List (On-Demand) and Spot Advisor discounts (excludes storage, snapshots, and RI/Savings Plans)."
)

// notifyHook returns a HookFunc that dispatches notifications for the given event.
// The returned function is placement-agnostic — callers attach it as either a
// PreHook or PostHook depending on the event semantics:
//
//   - PreHook (Recovery): notification fires before the status write.
//     The payloadFn receives the pre-mutation object.
//   - PostHook (Start, Success, Failure, PhaseChange): notification fires after a
//     successful write. The payloadFn receives the written object with final state.
//
// Returns nil when the dispatcher is not configured or no notifications exist,
// so callers can unconditionally assign it.
func (s *state) notifyHook(event hibernatorv1alpha1.NotificationEvent, payloadFn func(*hibernatorv1alpha1.HibernatePlan) notification.Payload) func(context.Context, *hibernatorv1alpha1.HibernatePlan) error {
	if s.Notifier == nil {
		return nil
	}
	notifications := s.PlanCtx.Notifications
	if len(notifications) == 0 {
		return nil
	}

	return func(ctx context.Context, plan *hibernatorv1alpha1.HibernatePlan) error {
		payload := payloadFn(plan)
		connectors := enrichConnectorInfo(ctx, s.APIReader, plan.Namespace, payload.Targets)
		s.enrichCostSummary(ctx, plan, &payload, connectors)
		for i := range notifications {
			submitForNotification(ctx, s.Notifier, &notifications[i], event, payload)
		}
		return nil
	}
}

// phaseChangePostHook returns a PostHook that dispatches PhaseChange notifications.
// It captures previousPhase before the status write and reads the new phase from the
// written object. Returns nil if no dispatcher or notifications.
func (s *state) phaseChangePostHook(previousPhase hibernatorv1alpha1.PlanPhase) func(context.Context, *hibernatorv1alpha1.HibernatePlan) error {
	if s.Notifier == nil {
		return nil
	}
	notifications := s.PlanCtx.Notifications
	if len(notifications) == 0 {
		return nil
	}

	return func(ctx context.Context, plan *hibernatorv1alpha1.HibernatePlan) error {
		payload := buildPayload(plan, hibernatorv1alpha1.EventPhaseChange, s.Clock.Now)
		payload.PreviousPhase = string(previousPhase)
		enrichConnectorInfo(ctx, s.APIReader, plan.Namespace, payload.Targets)
		for i := range notifications {
			submitForNotification(ctx, s.Notifier, &notifications[i], hibernatorv1alpha1.EventPhaseChange, payload)
		}
		return nil
	}
}

// chainHooks combines multiple HookFunc functions into one. Any nil hooks in the
// variadic list are skipped. Returns nil if all inputs are nil.
func chainHooks[T client.Object](hooks ...func(context.Context, T) error) func(context.Context, T) error {
	var nonNil []func(context.Context, T) error
	for _, h := range hooks {
		if h != nil {
			nonNil = append(nonNil, h)
		}
	}
	if len(nonNil) == 0 {
		return nil
	}
	if len(nonNil) == 1 {
		return nonNil[0]
	}
	return func(ctx context.Context, obj T) error {
		for _, h := range nonNil {
			if err := h(ctx, obj); err != nil {
				return err
			}
		}
		return nil
	}
}

// submitForNotification checks whether the notification subscribes to the given
// event and, for each matching sink, submits a DispatchRequest to the dispatcher.
func submitForNotification(_ context.Context, n notification.Notifier, notif *hibernatorv1alpha1.HibernateNotification, event hibernatorv1alpha1.NotificationEvent, payload notification.Payload) {
	if !subscribesToEvent(notif, event) {
		return
	}

	done := make(map[string]struct{})
	for _, sink := range notif.Spec.Sinks {
		// Ensure with deduplication of sinks by name within a notification
		// to avoid sending duplicate requests for functionally identical sinks.
		if _, ok := done[sink.Name]; ok {
			continue
		}
		done[sink.Name] = struct{}{}

		req := notification.Request{
			Payload:         payload,
			SinkName:        sink.Name,
			SinkType:        string(sink.Type),
			SecretRef:       sink.SecretRef,
			NotificationRef: client.ObjectKeyFromObject(notif),
		}
		if sink.TemplateRef != nil {
			req.TemplateRef = sink.TemplateRef
		}
		n.Submit(req)
	}
}

// subscribesToEvent returns true if the notification's OnEvents list contains the
// given event.
func subscribesToEvent(notif *hibernatorv1alpha1.HibernateNotification, event hibernatorv1alpha1.NotificationEvent) bool {
	return slices.Contains(notif.Spec.OnEvents, event)
}

// buildPayload constructs a notification.Payload from the plan's current status.
func buildPayload(plan *hibernatorv1alpha1.HibernatePlan, event hibernatorv1alpha1.NotificationEvent, clk func() time.Time) notification.Payload {
	p := notification.Payload{
		Plan: notification.PlanInfo{
			Name:        plan.Name,
			Namespace:   plan.Namespace,
			Labels:      plan.Labels,
			Annotations: plan.Annotations,
		},
		Event:        string(event),
		Timestamp:    clk(),
		Phase:        string(plan.Status.Phase),
		Operation:    string(plan.Status.CurrentOperation),
		Trigger:      string(plan.Status.OperationTrigger),
		CycleID:      plan.Status.CurrentCycleID,
		ErrorMessage: plan.Status.ErrorMessage,
		RetryCount:   plan.Status.RetryCount,
	}

	// Index spec targets by name for connector ref lookup.
	specTargets := make(map[string]*hibernatorv1alpha1.Target, len(plan.Spec.Targets))
	for i := range plan.Spec.Targets {
		specTargets[plan.Spec.Targets[i].Name] = &plan.Spec.Targets[i]
	}

	targets := make([]notification.TargetInfo, len(plan.Status.Executions))
	for i, exec := range plan.Status.Executions {
		targets[i] = notification.TargetInfo{
			Name:     exec.Target,
			Executor: exec.Executor,
			State:    string(exec.State),
			Message:  exec.Message,
		}

		if spec, ok := specTargets[exec.Target]; ok {
			targets[i].Connector = notification.ConnectorInfo{
				Kind: spec.ConnectorRef.Kind,
				Name: spec.ConnectorRef.Name,
			}
		}
	}
	p.Targets = targets
	return p
}

// enrichConnectorInfo populates cloud-specific fields on each target's
// ConnectorInfo by reading the referenced CloudProvider or K8SCluster
// resources, and returns a cost.ConnectorLookup built from those same reads
// so cost projection needs no duplicate Kubernetes API calls. Errors are
// silently ignored — connector metadata is best-effort for notification
// rendering.
func enrichConnectorInfo(ctx context.Context, reader client.Reader, namespace string, targets []notification.TargetInfo) cost.ConnectorLookup {
	var lookup cost.ConnectorLookup
	if reader == nil {
		return lookup
	}

	for i := range targets {
		ci := &targets[i].Connector
		if ci.Kind == "" || ci.Name == "" {
			continue
		}

		ns := namespace
		key := ns + "/" + ci.Name
		switch ci.Kind {
		case "CloudProvider":
			var cp hibernatorv1alpha1.CloudProvider
			if err := reader.Get(ctx, client.ObjectKey{Namespace: ns, Name: ci.Name}, &cp); err != nil {
				continue
			}
			ci.Provider = string(cp.Spec.Type)
			if cp.Spec.AWS != nil {
				ci.AccountID = cp.Spec.AWS.AccountId
				ci.Region = cp.Spec.AWS.Region
				if cp.Spec.AWS.Region != "" {
					if lookup.CloudProviderRegions == nil {
						lookup.CloudProviderRegions = make(map[string]string)
					}
					lookup.CloudProviderRegions[key] = cp.Spec.AWS.Region
				}
			}

		case "K8SCluster":
			var kc hibernatorv1alpha1.K8SCluster
			if err := reader.Get(ctx, client.ObjectKey{Namespace: ns, Name: ci.Name}, &kc); err != nil {
				continue
			}
			if lookup.K8SClusters == nil {
				lookup.K8SClusters = make(map[string]cost.K8SClusterRegionRef)
			}
			lookup.K8SClusters[key] = cost.K8SClusterRegionFromCRD(&kc)

			if kc.Spec.EKS != nil {
				ci.ClusterName = kc.Spec.EKS.Name
				ci.Region = kc.Spec.EKS.Region
			} else if kc.Spec.GKE != nil {
				ci.ClusterName = kc.Spec.GKE.Name
				ci.Region = kc.Spec.GKE.Location
				ci.ProjectID = kc.Spec.GKE.Project
			} else if kc.Spec.K8S != nil {
				ci.ClusterName = lo.Ternary(kc.Spec.K8S.InCluster, "in-cluster", "remote")
			}

			// Resolve cloud provider fields via ProviderRef if present.
			if kc.Spec.ProviderRef != nil {
				provNS := kc.Spec.ProviderRef.Namespace
				if provNS == "" {
					provNS = ns
				}
				var cp hibernatorv1alpha1.CloudProvider
				if err := reader.Get(ctx, client.ObjectKey{Namespace: provNS, Name: kc.Spec.ProviderRef.Name}, &cp); err == nil {
					ci.Provider = string(cp.Spec.Type)
					if cp.Spec.AWS != nil {
						ci.AccountID = cp.Spec.AWS.AccountId
						ci.Region = lo.Ternary(ci.Region == "", cp.Spec.AWS.Region, ci.Region)
						if cp.Spec.AWS.Region != "" {
							if lookup.CloudProviderRegions == nil {
								lookup.CloudProviderRegions = make(map[string]string)
							}
							lookup.CloudProviderRegions[provNS+"/"+kc.Spec.ProviderRef.Name] = cp.Spec.AWS.Region
						}
					}

					// TODO: handle GCP provider fields if needed
				}
			}
		}
	}

	return lookup
}

// enrichCostSummary attaches a best-effort CostSummary to payload for shutdown
// progress/success projections and wakeup success cycle realizations. It is a
// no-op when the projector or API reader is nil, for all other event/operation
// pairs, or if the restore ConfigMap cannot be read.
func (s *state) enrichCostSummary(ctx context.Context, plan *hibernatorv1alpha1.HibernatePlan, payload *notification.Payload, connectors cost.ConnectorLookup) {
	if s.CostProjector == nil || s.APIReader == nil || plan == nil || payload == nil {
		return
	}

	event := hibernatorv1alpha1.NotificationEvent(payload.Event)
	op := hibernatorv1alpha1.PlanOperation(payload.Operation)

	switch {
	case op == hibernatorv1alpha1.OperationHibernate && (event == hibernatorv1alpha1.EventExecutionProgress || event == hibernatorv1alpha1.EventSuccess):
		completed := make(map[string]struct{})
		for _, exec := range plan.Status.Executions {
			if exec.State == hibernatorv1alpha1.StateCompleted {
				completed[exec.Target] = struct{}{}
			}
		}
		if len(completed) == 0 {
			return
		}

		var cm corev1.ConfigMap
		if err := s.APIReader.Get(ctx, client.ObjectKey{Namespace: plan.Namespace, Name: restore.GetRestoreConfigMap(plan.Name)}, &cm); err != nil {
			s.Log.V(1).Info("unable to read restore ConfigMap for cost projection", "plan", client.ObjectKeyFromObject(plan), "error", err)
			return
		}

		summary := s.CostProjector.ProjectProgress(plan, &cm, connectors, completed, s.Clock.Now())
		applyOperationCostSummary(payload, summary, costProjectionDisclaimer)

	case op == hibernatorv1alpha1.OperationWakeUp && event == hibernatorv1alpha1.EventSuccess:
		var cm corev1.ConfigMap
		if err := s.APIReader.Get(ctx, client.ObjectKey{Namespace: plan.Namespace, Name: restore.GetRestoreConfigMap(plan.Name)}, &cm); err != nil {
			s.Log.V(1).Info("unable to read restore ConfigMap for cycle realization", "plan", client.ObjectKeyFromObject(plan), "error", err)
			return
		}

		summary := s.CostProjector.ProjectCycleRealization(plan, &cm, connectors, plan.Status.CurrentCycleID, s.Clock.Now())
		applyOperationCostSummary(payload, summary, costRealizationDisclaimer)
	}
}

func applyOperationCostSummary(payload *notification.Payload, summary *cost.OperationCostSummary, disclaimer string) {
	if summary == nil {
		return
	}
	payload.CostSummary = toNotificationCostSummary(summary, disclaimer)
	for i := range payload.Targets {
		tc, ok := summary.Targets[payload.Targets[i].Name]
		if !ok {
			continue
		}
		payload.Targets[i].Cost = &notification.TargetCost{
			Status:              string(tc.Status),
			HourlySavingsUSD:    tc.HourlySavingsUSD,
			ProjectedMonthlyUSD: tc.ProjectedMonthlyUSD,
			RealizedSavingsUSD:  tc.RealizedSavingsUSD,
		}
	}
}

func toNotificationCostSummary(summary *cost.OperationCostSummary, disclaimer string) *notification.CostSummary {
	if summary == nil {
		return nil
	}
	return &notification.CostSummary{
		Kind:                string(summary.Kind),
		Currency:            summary.Currency,
		HourlySavingsUSD:    summary.HourlySavingsUSD,
		ProjectedWeeklyUSD:  summary.ProjectedWeeklyUSD,
		ProjectedMonthlyUSD: summary.ProjectedMonthlyUSD,
		CompletedTargets:    summary.CompletedTargets,
		EstimatedTargets:    summary.EstimatedTargets,
		TotalTargets:        summary.TotalTargets,
		HibernatedHours:     summary.HibernatedHours,
		RealizedSavingsUSD:  summary.RealizedSavingsUSD,
		Partial:             summary.Partial,
		Disclaimer:          disclaimer,
	}
}

// executionProgressPostHook returns a PostHook that dispatches ExecutionProgress
// notifications for every target whose execution state changed between
// prevSnapshot and the written plan. Returns nil when no dispatcher or
// notifications exist, so callers can unconditionally assign it.
//
// The PostHook compares prevSnapshot (captured before mutation) against the
// written object's Executions to identify targets that transitioned state.
// For each changed target a separate notification is dispatched with
// TargetExecution pointing to that specific target.
func (s *state) executionProgressPostHook(
	prevSnapshot map[string]executionSnapshot,
) func(context.Context, *hibernatorv1alpha1.HibernatePlan) error {
	if s.Notifier == nil {
		return nil
	}
	notifications := s.PlanCtx.Notifications
	if len(notifications) == 0 {
		return nil
	}

	return func(ctx context.Context, plan *hibernatorv1alpha1.HibernatePlan) error {
		payload := buildPayload(plan, hibernatorv1alpha1.EventExecutionProgress, s.Clock.Now)

		changed := make([]int, 0, len(payload.Targets))
		for i, target := range payload.Targets {
			prev, ok := prevSnapshot[target.Name]
			if ok && prev.State == hibernatorv1alpha1.ExecutionState(target.State) {
				continue
			}
			changed = append(changed, i)
		}
		if len(changed) == 0 {
			return nil
		}

		connectors := enrichConnectorInfo(ctx, s.APIReader, plan.Namespace, payload.Targets)
		s.enrichCostSummary(ctx, plan, &payload, connectors)

		for _, idx := range changed {
			target := payload.Targets[idx]
			payload.TargetExecution = &target
			for i := range notifications {
				submitForNotification(ctx, s.Notifier, &notifications[i], hibernatorv1alpha1.EventExecutionProgress, payload)
			}
		}

		return nil
	}
}
