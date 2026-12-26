/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package webhook

import (
	"time"

	"github.com/ardikabs/hibernator/internal/notification/sink"
)

// config is the expected JSON schema for the Secret's "config" key.
type config struct {
	// URL is the endpoint to POST notifications to.
	URL string `json:"url"`
	// Headers are additional HTTP headers to include in the request.
	Headers map[string]string `json:"headers,omitempty"`
	// EnableRenderer when true, renders the payload through the template engine
	// and includes the result in the "rendered" field of the JSON body.
	EnableRenderer bool `json:"enable_renderer,omitempty"`
}

// webhookBody is the JSON body sent to the webhook endpoint.
type webhookBody struct {
	// Context carries the structured notification event data as a webhook-specific DTO.
	Context webhookContext `json:"context"`
	// Rendered is the template-rendered message string.
	// Omitted when `enable_renderer` is false or unset.
	Rendered string `json:"rendered,omitempty"`
}

// webhookContext is the DTO representation of notification event data
// for webhook JSON payloads. It mirrors sink.Payload with explicit JSON
// tags on all nested types for clean, predictable serialization.
type webhookContext struct {
	// Plan carries plan metadata.
	Plan webhookPlanInfo `json:"plan"`
	// Event is the hook point that triggered this notification (e.g., "Start", "Failure").
	Event string `json:"event"`
	// Timestamp is when the event occurred.
	Timestamp time.Time `json:"timestamp"`
	// Phase is the plan phase after the transition.
	Phase string `json:"phase"`
	// PreviousPhase is the plan phase before the transition (empty on Start).
	PreviousPhase string `json:"previousPhase,omitempty"`
	// Operation is the current operation: "Hibernate" or "WakeUp".
	Operation string `json:"operation"`
	// CycleID is the current execution cycle identifier.
	CycleID string `json:"cycleId"`
	// Targets holds per-target execution state (available on Success/Failure).
	Targets []webhookTargetInfo `json:"targets,omitempty"`
	// TargetExecution holds the individual target whose execution state just
	// changed. Populated only for ExecutionProgress events.
	TargetExecution *webhookTargetInfo `json:"targetExecution,omitempty"`
	// ErrorMessage provides error details (Failure/Recovery only).
	ErrorMessage string `json:"errorMessage,omitempty"`
	// RetryCount is the current retry attempt number (Recovery/Failure only).
	RetryCount int32 `json:"retryCount,omitempty"`
	// CostSummary carries best-effort cost projection or cycle realization figures.
	CostSummary *webhookCostSummary `json:"costSummary,omitempty"`
	// SinkName is the human-readable name of the sink being dispatched to.
	SinkName string `json:"sinkName"`
	// SinkType is the sink provider type (e.g., "slack", "telegram", "webhook").
	SinkType string `json:"sinkType"`
}

// webhookPlanInfo is the DTO representation of plan metadata for webhook JSON payloads.
type webhookPlanInfo struct {
	// Name is the plan name.
	Name string `json:"name"`
	// Namespace is the Kubernetes namespace.
	Namespace string `json:"namespace"`
	// Labels are the plan labels.
	Labels map[string]string `json:"labels,omitempty"`
	// Annotations are the plan annotations.
	Annotations map[string]string `json:"annotations,omitempty"`
}

// webhookTargetInfo is the DTO representation of a target's execution state
// for webhook JSON payloads. It mirrors sink.TargetInfo with explicit JSON tags.
type webhookTargetInfo struct {
	// Name is the target name.
	Name string `json:"name"`
	// Executor is the executor type (e.g., "rds", "eks").
	Executor string `json:"executor"`
	// State is the execution state (e.g., "Completed", "Failed").
	State string `json:"state"`
	// Message provides details for the target's execution state.
	Message string `json:"message,omitempty"`
	// Connector carries resolved connector metadata.
	Connector webhookConnectorInfo `json:"connector,omitempty"`
	// Cost carries compact best-effort cost figures for this target.
	Cost *webhookTargetCost `json:"cost,omitempty"`
}

// webhookTargetCost is the DTO representation of compact best-effort cost figures
// for a single target in webhook JSON payloads.
type webhookTargetCost struct {
	// Status is the target's cost-estimation coverage: "estimated", "partial", "no_data", or "unsupported".
	Status string `json:"status"`
	// HourlySavingsUSD is the target's estimated hourly compute savings.
	HourlySavingsUSD float64 `json:"hourlySavingsUSD,omitempty"`
	// ProjectedMonthlyUSD is the target's projected monthly savings (projection only).
	ProjectedMonthlyUSD float64 `json:"projectedMonthlyUSD,omitempty"`
	// RealizedSavingsUSD is the target's estimated realized savings for the completed cycle (realization only).
	RealizedSavingsUSD float64 `json:"realizedSavingsUSD,omitempty"`
}

// webhookConnectorInfo is the DTO representation of connector metadata
// for webhook JSON payloads.
type webhookConnectorInfo struct {
	// Kind is the connector type: "CloudProvider" or "K8SCluster".
	Kind string `json:"kind,omitempty"`
	// Name is the connector resource name.
	Name string `json:"name,omitempty"`
	// Provider is the cloud provider type (e.g., "aws", "gcp").
	Provider string `json:"provider,omitempty"`
	// AccountID is the cloud account identifier, it is relevant for AWS cloud provider.
	AccountID string `json:"accountId,omitempty"`
	// ProjectID is the cloud project identifier, it is relevant for GCP cloud provider.
	ProjectID string `json:"projectId,omitempty"`
	// Region is the cloud region.
	Region string `json:"region,omitempty"`
	// ClusterName is the Kubernetes cluster name.
	ClusterName string `json:"clusterName,omitempty"`
}

// webhookCostSummary is the DTO representation of best-effort cost projection
// or cycle realization figures for webhook JSON payloads.
type webhookCostSummary struct {
	// Kind is "projection" (during/after shutdown) or "realization" (after wakeup).
	Kind string `json:"kind"`
	// Currency is the rate card currency code (e.g., "USD").
	Currency string `json:"currency"`
	// HourlySavingsUSD is the estimated hourly compute savings across completed estimable targets (projection) or all estimable targets (realization).
	HourlySavingsUSD float64 `json:"hourlySavingsUSD"`
	// ProjectedWeeklyUSD is HourlySavingsUSD multiplied by scheduled off-hours per week (projection only).
	ProjectedWeeklyUSD float64 `json:"projectedWeeklyUSD,omitempty"`
	// ProjectedMonthlyUSD is ProjectedWeeklyUSD scaled to a 30-day month (projection only).
	ProjectedMonthlyUSD float64 `json:"projectedMonthlyUSD,omitempty"`
	// CompletedTargets is the number of targets in Completed state (projection only).
	CompletedTargets int `json:"completedTargets,omitempty"`
	// EstimatedTargets is the number of targets with priced compute units included in HourlySavingsUSD.
	EstimatedTargets int `json:"estimatedTargets"`
	// TotalTargets is the total number of targets in the plan.
	TotalTargets int `json:"totalTargets"`
	// HibernatedHours is the actual elapsed duration of the completed hibernation cycle in hours (realization only).
	HibernatedHours float64 `json:"hibernatedHours,omitempty"`
	// RealizedSavingsUSD is HourlySavingsUSD multiplied by HibernatedHours (realization only).
	RealizedSavingsUSD float64 `json:"realizedSavingsUSD,omitempty"`
	// Partial is true when some targets are unsupported, unpriced, or priced with fallback/incomplete region data.
	Partial bool `json:"partial,omitempty"`
	// Disclaimer is a short best-effort note clarifying compute pricing assumptions (AWS Price List and Spot Advisor discounts).
	Disclaimer string `json:"disclaimer,omitempty"`
}

// toWebhookContext converts a sink.Payload to the webhook-specific DTO.
func toWebhookContext(p sink.Payload) webhookContext {
	targets := make([]webhookTargetInfo, len(p.Targets))
	for i, t := range p.Targets {
		targets[i] = toWebhookTargetInfo(t)
	}
	var targetExec *webhookTargetInfo
	if p.TargetExecution != nil {
		te := toWebhookTargetInfo(*p.TargetExecution)
		targetExec = &te
	}
	var costSummary *webhookCostSummary
	if p.CostSummary != nil {
		cs := webhookCostSummary{
			Kind:                p.CostSummary.Kind,
			Currency:            p.CostSummary.Currency,
			HourlySavingsUSD:    p.CostSummary.HourlySavingsUSD,
			ProjectedWeeklyUSD:  p.CostSummary.ProjectedWeeklyUSD,
			ProjectedMonthlyUSD: p.CostSummary.ProjectedMonthlyUSD,
			CompletedTargets:    p.CostSummary.CompletedTargets,
			EstimatedTargets:    p.CostSummary.EstimatedTargets,
			TotalTargets:        p.CostSummary.TotalTargets,
			HibernatedHours:     p.CostSummary.HibernatedHours,
			RealizedSavingsUSD:  p.CostSummary.RealizedSavingsUSD,
			Partial:             p.CostSummary.Partial,
			Disclaimer:          p.CostSummary.Disclaimer,
		}
		costSummary = &cs
	}
	return webhookContext{
		Plan: webhookPlanInfo{
			Name:        p.Plan.Name,
			Namespace:   p.Plan.Namespace,
			Labels:      p.Plan.Labels,
			Annotations: p.Plan.Annotations,
		},
		Event:           p.Event,
		Timestamp:       p.Timestamp,
		Phase:           p.Phase,
		PreviousPhase:   p.PreviousPhase,
		Operation:       p.Operation,
		CycleID:         p.CycleID,
		Targets:         targets,
		TargetExecution: targetExec,
		ErrorMessage:    p.ErrorMessage,
		RetryCount:      p.RetryCount,
		CostSummary:     costSummary,
		SinkName:        p.SinkName,
		SinkType:        p.SinkType,
	}
}

// toWebhookTargetInfo converts a sink.TargetInfo to the webhook-specific DTO.
func toWebhookTargetInfo(t sink.TargetInfo) webhookTargetInfo {
	var cost *webhookTargetCost
	if t.Cost != nil {
		cost = &webhookTargetCost{
			Status:              t.Cost.Status,
			HourlySavingsUSD:    t.Cost.HourlySavingsUSD,
			ProjectedMonthlyUSD: t.Cost.ProjectedMonthlyUSD,
			RealizedSavingsUSD:  t.Cost.RealizedSavingsUSD,
		}
	}
	return webhookTargetInfo{
		Name:     t.Name,
		Executor: t.Executor,
		State:    t.State,
		Message:  t.Message,
		Connector: webhookConnectorInfo{
			Kind:        t.Connector.Kind,
			Name:        t.Connector.Name,
			Provider:    t.Connector.Provider,
			AccountID:   t.Connector.AccountID,
			ProjectID:   t.Connector.ProjectID,
			Region:      t.Connector.Region,
			ClusterName: t.Connector.ClusterName,
		},
		Cost: cost,
	}
}
