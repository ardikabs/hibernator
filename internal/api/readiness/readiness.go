/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package readiness

import (
	"encoding/json"
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// Status represents the wakeup readiness state of a target or plan (F5).
type Status string

const (
	// StatusReady indicates restore data is present, live, non-empty, and has no exclusions.
	StatusReady Status = "Ready"
	// StatusRestored indicates restore data was already consumed by a wakeup (either in the
	// current wakeup cycle or in the completed cycle of an active plan).
	StatusRestored Status = "Restored"
	// StatusDegraded indicates restore data is partial, stale/non-live, empty, or has excluded resources.
	StatusDegraded Status = "Degraded"
	// StatusUnknown indicates restore data is missing or unreadable.
	StatusUnknown Status = "Unknown"
)

// IsPlanEffectivelyActive reports whether plan is running (Active, or Suspended while Active).
func IsPlanEffectivelyActive(plan *hibernatorv1alpha1.HibernatePlan) bool {
	if plan == nil {
		return false
	}
	if plan.Status.Phase == hibernatorv1alpha1.PhaseActive {
		return true
	}
	return plan.Status.Phase == hibernatorv1alpha1.PhaseSuspended &&
		plan.Annotations[wellknown.AnnotationSuspendedAtPhase] == string(hibernatorv1alpha1.PhaseActive)
}

// TargetReadiness describes wakeup readiness for a single HibernatePlan target.
type TargetReadiness struct {
	Target         string       `json:"target"`
	Executor       string       `json:"executor"`
	HasRestoreData bool         `json:"hasRestoreData"`
	IsLive         bool         `json:"isLive"`
	ResourceCount  int          `json:"resourceCount"`
	ExcludedKeys   []string     `json:"excludedKeys,omitempty"`
	StaleKeys      []string     `json:"staleKeys,omitempty"`
	CapturedAt     *metav1.Time `json:"capturedAt,omitempty"`
	CycleID        string       `json:"cycleId,omitempty"`
	Status         Status       `json:"status"`
	Message        string       `json:"message,omitempty"`
}

// PlanReadiness aggregates wakeup readiness across all targets of a HibernatePlan.
type PlanReadiness struct {
	Status  Status            `json:"status"`
	Targets []TargetReadiness `json:"targets,omitempty"`
	Summary string            `json:"summary"`
}

// Summarize evaluates wakeup readiness for plan using its restore ConfigMap cm.
func Summarize(plan *hibernatorv1alpha1.HibernatePlan, cm *corev1.ConfigMap) PlanReadiness {
	if plan == nil || len(plan.Spec.Targets) == 0 {
		return PlanReadiness{
			Status:  StatusUnknown,
			Summary: "no targets defined",
		}
	}

	targets := make([]TargetReadiness, 0, len(plan.Spec.Targets))
	var readyCount, restoredCount, degradedCount, unknownCount int

	for _, target := range plan.Spec.Targets {
		tr := summarizeTarget(plan, target, cm)
		targets = append(targets, tr)
		switch tr.Status {
		case StatusReady:
			readyCount++
		case StatusRestored:
			restoredCount++
		case StatusDegraded:
			degradedCount++
		default:
			unknownCount++
		}
	}

	total := len(targets)
	active := IsPlanEffectivelyActive(plan)
	switch {
	case readyCount == total:
		return PlanReadiness{
			Status:  StatusReady,
			Targets: targets,
			Summary: fmt.Sprintf("all %d target(s) have live restore data", total),
		}
	case restoredCount == total:
		summary := fmt.Sprintf("all %d target(s) restored", total)
		if active {
			summary = fmt.Sprintf("all %d target(s) restored; fresh restore data captured on next hibernation", total)
		}
		return PlanReadiness{
			Status:  StatusRestored,
			Targets: targets,
			Summary: summary,
		}
	case readyCount+restoredCount == total:
		return PlanReadiness{
			Status:  StatusReady,
			Targets: targets,
			Summary: fmt.Sprintf("%d/%d target(s) ready (%d restored)", readyCount, total, restoredCount),
		}
	case unknownCount == total:
		return PlanReadiness{
			Status:  StatusUnknown,
			Targets: targets,
			Summary: fmt.Sprintf("no valid restore data available for %d target(s)", total),
		}
	case active && degradedCount == 0 && readyCount == 0 && restoredCount > 0:
		return PlanReadiness{
			Status:  StatusRestored,
			Targets: targets,
			Summary: fmt.Sprintf("%d/%d target(s) restored (%d not yet captured)", restoredCount, total, unknownCount),
		}
	default:
		summary := fmt.Sprintf("%d/%d target(s) ready (%d degraded, %d unknown)", readyCount, total, degradedCount, unknownCount)
		if restoredCount > 0 {
			summary = fmt.Sprintf("%d/%d target(s) ready (%d restored, %d degraded, %d unknown)", readyCount, total, restoredCount, degradedCount, unknownCount)
		}
		return PlanReadiness{
			Status:  StatusDegraded,
			Targets: targets,
			Summary: summary,
		}
	}
}

func summarizeTarget(plan *hibernatorv1alpha1.HibernatePlan, target hibernatorv1alpha1.Target, cm *corev1.ConfigMap) TargetReadiness {
	tr := TargetReadiness{
		Target:   target.Name,
		Executor: target.Type,
		Status:   StatusUnknown,
	}

	if cm == nil {
		tr.Message = "restore ConfigMap not found"
		return tr
	}

	raw, ok := cm.Data[fmt.Sprintf("%s.json", target.Name)]
	if !ok || raw == "" {
		tr.Message = "no restore entry for target"
		return tr
	}

	var data restore.Data
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		tr.Message = fmt.Sprintf("malformed restore data: %v", err)
		return tr
	}

	var excludedKeys, staleKeys []string
	for key, st := range data.Status {
		if st.Excluded {
			excludedKeys = append(excludedKeys, key)
		}
		if st.StaleCount > 0 {
			staleKeys = append(staleKeys, key)
		}
	}
	sort.Strings(excludedKeys)
	sort.Strings(staleKeys)

	tr.HasRestoreData = true
	tr.IsLive = data.IsLive
	tr.ResourceCount = len(data.State)
	tr.ExcludedKeys = excludedKeys
	tr.StaleKeys = staleKeys
	tr.CapturedAt = data.CapturedAt
	tr.CycleID = data.CycleID

	restoredAnnotated := cm.Annotations[wellknown.AnnotationRestoredPrefix+target.Name] == "true"

	switch {
	case !data.IsLive && restoredAnnotated && plan.Status.Phase == hibernatorv1alpha1.PhaseWakingUp:
		tr.Status = StatusRestored
		tr.Message = "target restored in current wakeup; fresh restore data will be captured on next hibernation"
	case !data.IsLive && IsPlanEffectivelyActive(plan):
		tr.Status = StatusRestored
		tr.Message = "restore data consumed by previous wakeup; fresh state will be captured on next hibernation"
	case !data.IsLive:
		tr.Status = StatusDegraded
		tr.Message = "restore data is not live"
	case len(excludedKeys) > 0:
		tr.Status = StatusDegraded
		tr.Message = fmt.Sprintf("%d resource(s) excluded from wakeup", len(excludedKeys))
	case len(data.State) == 0:
		tr.Status = StatusDegraded
		tr.Message = "restore data contains 0 resources"
	default:
		tr.Status = StatusReady
		tr.Message = fmt.Sprintf("%d resource(s) ready to restore", len(data.State))
	}

	return tr
}
