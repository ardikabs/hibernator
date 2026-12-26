/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/suspension"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// Gate defines a function that checks if a transition should be intercepted.
// It returns a Handler to redirect the flow, or nil to "pass" through the gate.
type Gate func(s *state) Handler

// deletionGate checks plans that are being deleted, routing them to finalizer
// cleanup regardless of their current phase.
//
// Returns a lifecycleState in delete mode when DeletionTimestamp is set and non-zero;
// returns nil (pass through) otherwise.
func deletionGate(s *state) Handler {
	plan := s.plan()

	if !plan.DeletionTimestamp.IsZero() {
		return &lifecycleState{state: s, delete: true}
	}

	return nil
}

// suspensionGate acts as the gatekeeper for entering the suspended state.
// It implements the priority logic for manual vs. automated suspension.
func suspensionGate(s *state) Handler {
	plan := s.plan()

	// 1. Bypass check: If we are already there, the gate is open.
	if plan.Status.Phase == hibernatorv1alpha1.PhaseSuspended {
		return nil
	}

	// 2. The "Manual-Intent" Gate
	if plan.Spec.Suspend {
		return &preSuspensionState{state: s}
	}

	// 3. The "Auto-Suspension" Gate
	return s.checkAutoSuspendAnnotation()
}

// checkAutoSuspendAnnotation routes to preSuspensionState when the suspend-until
// annotation carries a future deadline, whatever Spec.Suspend says (annotation-only
// suspension, see internal/suspension). An unparseable or past deadline is ignored.
func (s *state) checkAutoSuspendAnnotation() Handler {
	plan := s.plan()
	deadline, present, err := suspension.Deadline(plan.Annotations)
	if !present {
		return nil
	}

	val := plan.Annotations[wellknown.AnnotationSuspendUntil]
	if err != nil {
		s.Log.Error(err, "invalid suspend-until format, ignoring...",
			"plan", s.Key.String(),
			"suspend-until", val)
		return nil
	}

	if s.Clock.Now().Before(deadline) {
		return &preSuspensionState{state: s}
	}

	s.Log.Info("suspend-until deadline is already in the past, ignoring...",
		"plan", s.Key.String(),
		"suspend-until", val)

	return nil
}

// isRevertEligible reports whether the plan is in a phase that accepts the revert
// annotation:
//   - PhaseError: recovery from a failed cycle.
//   - PhaseHibernating: halt an in-progress hibernation (draining active Jobs) and
//     roll back targets that already captured live restore data.
//   - PhaseSuspended (when suspended-at-phase == Hibernating): roll back a
//     hibernation that was previously halted via suspension.
//
// Mid-WakingUp revert is intentionally not supported (see mid-hibernation revert spec).
func isRevertEligible(plan *hibernatorv1alpha1.HibernatePlan) bool {
	switch plan.Status.Phase {
	case hibernatorv1alpha1.PhaseError, hibernatorv1alpha1.PhaseHibernating:
		return true
	case hibernatorv1alpha1.PhaseSuspended:
		return plan.Annotations != nil &&
			plan.Annotations[wellknown.AnnotationSuspendedAtPhase] == string(hibernatorv1alpha1.PhaseHibernating)
	default:
		return false
	}
}

// revertGate intercepts plans in revert-eligible phases (Error, Hibernating, or
// Suspended-at-Hibernating) that have the revert annotation set, routing them to
// the dedicated revert handler. Revert is evaluated as a gate before phase-based
// dispatch (and after deletionGate and suspensionGate).
//
// If OperationTrigger == TriggerRevert, the gate is skipped to prevent retry loops
// when a revert-triggered wakeup fails and returns to PhaseError. The user must
// manually remove and re-apply the revert annotation to retry.
func revertGate(s *state) Handler {
	plan := s.plan()

	if !isRevertEligible(plan) {
		return nil
	}

	if plan.Status.OperationTrigger == hibernatorv1alpha1.TriggerRevert {
		return nil
	}

	if plan.Annotations != nil && plan.Annotations[wellknown.AnnotationRevert] == "true" {
		return &revertState{state: s}
	}

	return nil
}
