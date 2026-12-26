/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"fmt"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/notification"
	statusmanager "github.com/ardikabs/hibernator/internal/provider/status"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// revertState handles plans with the revert annotation in PhaseError,
// PhaseHibernating, or PhaseSuspended (with suspended-at-phase == Hibernating).
//
// For mid-hibernation plans, revertState stops dispatching new stages/targets,
// gracefully drains any already-running shutdown Jobs via awaitExecutionDrain,
// persists partial ShutdownExecution history, clears suspension markers when
// coming from PhaseSuspended, and then orchestrates a selective wakeup
// (→ WakingUp) for targets with live restore data — or transitions directly to
// PhaseActive when no target captured live restore data (leaving the revert
// annotation for idleState to consume and auto-suspend during off-hours).
type revertState struct {
	*state
}

func (s *revertState) Handle(ctx context.Context) (StateResult, error) {
	plan := s.plan()
	sourcePhase := plan.Status.Phase
	log := s.Log.WithName("revert").WithValues("plan", s.Key.String(), "phase", sourcePhase)

	if plan.Annotations[wellknown.AnnotationRevert] != "true" {
		log.V(1).Info("revert annotation not present, skipping")
		return StateResult{}, nil
	}

	// The annotation comes from the informer snapshot, which can lag behind a Patch
	// the worker made itself: wakingUpState.OnError removes the annotation when a
	// revert wakeup fails, and a snapshot read before that Patch landed puts it
	// back. Only the API server knows whether the annotation is still pending, and
	// OperationTrigger no longer guards this path (setError clears it).
	// APIReader is nil only in tests that do not wire it; production always sets it.
	if s.APIReader != nil {
		live := &hibernatorv1alpha1.HibernatePlan{}
		if err := s.APIReader.Get(ctx, s.Key, live); err != nil {
			if apierrors.IsNotFound(err) {
				log.V(1).Info("plan no longer exists, nothing to revert")
				return StateResult{}, nil
			}
			// Not a PlanError, so state.OnError requeues; never revert on unverified data.
			return StateResult{}, err
		}
		if live.Annotations[wellknown.AnnotationRevert] != "true" {
			// Drop it from the in-memory plan only: it is already gone server-side, and
			// this stops the gate re-firing until a fresh snapshot arrives.
			log.Info("stale informer snapshot restored an annotation the worker had already consumed, skipping revert")
			delete(plan.Annotations, wellknown.AnnotationRevert)
			return StateResult{}, nil
		}
	}

	// Mid-hibernation (and Suspended-at-Hibernating, defensively in case suspension was
	// forced by drain deadline): wait for any in-flight shutdown Jobs to reach a terminal
	// state before dispatching wakeup Jobs, avoiding concurrent shutdown + wakeup races.
	fromMidHibernation := sourcePhase == hibernatorv1alpha1.PhaseHibernating ||
		sourcePhase == hibernatorv1alpha1.PhaseSuspended
	if fromMidHibernation {
		drained, result, err := s.awaitExecutionDrain(ctx)
		if err != nil {
			return result, err
		}
		if !drained {
			return result, nil
		}
	}

	// When reverting from PhaseSuspended, clear suspension markers before transitioning
	// out of PhaseSuspended so suspensionGate does not immediately re-suspend the plan
	// on the next reconcile tick.
	if sourcePhase == hibernatorv1alpha1.PhaseSuspended {
		if err := s.clearSuspensionForRevert(ctx, log, plan); err != nil {
			return StateResult{}, fmt.Errorf("failed to clear suspension before revert: %w", err)
		}
	}

	log.Info("reverting plan", "sourcePhase", sourcePhase)

	var partialShutdown *hibernatorv1alpha1.ExecutionOperationSummary
	if fromMidHibernation && hasExecutionProgress(plan) {
		partialShutdown = BuildOperationSummary(s.Clock, plan, hibernatorv1alpha1.OperationHibernate)
	}

	// Use PlanSnapshot targets when available for this cycle, matching transitionToWakingUp.
	// Runner handles skipping targets without live restore data as no-op.
	// NOTE: revert intentionally wakes the full snapshot; suspend partial-wakeup
	// seeding does not apply to manual revert (revert = full recovery).
	var targetList []hibernatorv1alpha1.Target
	if snap := plan.Status.PlanSnapshot; snap != nil && snap.CycleID == plan.Status.CurrentCycleID {
		targetList = snap.Targets
		log.V(1).Info("reusing plan snapshot targets for revert", "cycleID", snap.CycleID, "exception", snap.ExceptionName)
	} else if snap != nil {
		targetList = plan.Spec.Targets
		log.V(1).Info("plan snapshot cycleID mismatch for revert, using live plan targets",
			"snapshotCycleID", snap.CycleID, "currentCycleID", plan.Status.CurrentCycleID)
	} else {
		targetList = plan.Spec.Targets
		log.V(1).Info("no plan snapshot for current cycle, using live plan targets for revert")
	}

	// Check whether any target actually captured live restore data.
	hasLiveRestoreData := false
	for _, target := range targetList {
		data, err := s.RestoreManager.Load(ctx, plan.Namespace, plan.Name, target.Name)
		if err != nil {
			log.Error(err, "failed to check restore data for target", "target", target.Name)
			continue
		}
		if data != nil && data.IsLive {
			hasLiveRestoreData = true
			break
		}
	}

	currentCycleID := plan.Status.CurrentCycleID
	now := s.Clock.Now()

	if !hasLiveRestoreData {
		if fromMidHibernation {
			// No target captured live restore data during the halted hibernation —
			// nothing needs to be woken. Transition directly to PhaseActive and leave
			// the revert annotation for idleState to consume (auto-suspending through
			// the off-hours window if still in off-hours, or staying Active in on-hours).
			log.Info("no targets have live restore data after halting hibernation, transitioning to Active for post-revert completion")
			s.Statuses.PlanStatuses.Send(statusmanager.Update[*hibernatorv1alpha1.HibernatePlan]{
				NamespacedName: s.Key,
				Resource:       plan,
				Mutator: statusmanager.MutatorFunc[*hibernatorv1alpha1.HibernatePlan](func(p *hibernatorv1alpha1.HibernatePlan) {
					p.Status.Phase = hibernatorv1alpha1.PhaseActive
					p.Status.ErrorMessage = ""
					p.Status.OperationTrigger = hibernatorv1alpha1.TriggerRevert
					p.Status.LastTransitionTime = ptr.To(metav1.NewTime(now))
					if partialShutdown != nil && currentCycleID != "" {
						cycleIdx := findOrAppendCycle(&p.Status, currentCycleID)
						p.Status.ExecutionHistory[cycleIdx].ShutdownExecution = partialShutdown
						pruneCycleHistory(&p.Status)
					}
				}),
				PostHook: s.phaseChangePostHook(sourcePhase),
			})
			return StateResult{Requeue: true}, nil
		}

		// PhaseError guard against no-op revert: remove the annotation and stay in Error
		// so the user sees a clear failure.
		log.Info("no targets have live restore data, removing revert annotation and keeping plan in Error")
		orig := plan.DeepCopy()
		delete(plan.Annotations, wellknown.AnnotationRevert)
		if err := s.patchAndPreserveStatus(ctx, plan, client.MergeFrom(orig)); err != nil {
			return StateResult{}, err
		}
		s.Statuses.PlanStatuses.Send(statusmanager.Update[*hibernatorv1alpha1.HibernatePlan]{
			NamespacedName: s.Key,
			Resource:       plan,
			Mutator: statusmanager.MutatorFunc[*hibernatorv1alpha1.HibernatePlan](func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Status.ErrorMessage = "revert skipped: no targets have live restore data"
				p.Status.LastTransitionTime = ptr.To(metav1.NewTime(now))
			}),
		})
		return StateResult{Requeue: true}, nil
	}

	executions := buildExecutionsWithSeededSkips(targetList, nil, "", "Target pending revert wakeup")

	s.Statuses.PlanStatuses.Send(statusmanager.Update[*hibernatorv1alpha1.HibernatePlan]{
		NamespacedName: s.Key,
		Resource:       plan,
		Mutator: statusmanager.MutatorFunc[*hibernatorv1alpha1.HibernatePlan](func(p *hibernatorv1alpha1.HibernatePlan) {
			p.Status.Phase = hibernatorv1alpha1.PhaseWakingUp
			p.Status.CurrentStageIndex = 0
			p.Status.CurrentOperation = hibernatorv1alpha1.OperationWakeUp
			p.Status.Executions = executions
			p.Status.ErrorMessage = ""
			p.Status.LastTransitionTime = ptr.To(metav1.NewTime(now))
			p.Status.OperationTrigger = hibernatorv1alpha1.TriggerRevert
			if partialShutdown != nil && currentCycleID != "" {
				cycleIdx := findOrAppendCycle(&p.Status, currentCycleID)
				p.Status.ExecutionHistory[cycleIdx].ShutdownExecution = partialShutdown
				pruneCycleHistory(&p.Status)
			}
			// Revert annotation is preserved - idleState will consume it after wakeup. OperationTrigger=Revert records the revert origin.
		}),
		PostHook: chainHooks(
			s.notifyHook(hibernatorv1alpha1.EventStart, func(p *hibernatorv1alpha1.HibernatePlan) notification.Payload {
				return buildPayload(p, hibernatorv1alpha1.EventStart, s.Clock.Now)
			}),
			s.phaseChangePostHook(sourcePhase),
		),
	})

	log.V(1).Info("queued transition to WakingUp for revert", "cycleID", currentCycleID)
	return StateResult{Requeue: true}, nil
}

// OnDeadline is invoked when the execution drain timeout expires before in-flight
// shutdown Jobs reach a terminal state. Unlike preSuspensionState, revert must not
// force PhaseWakingUp while a shutdown Job may still be running (risking concurrent
// shutdown and wakeup on the same target). Instead, it clears the revert annotation
// (and any suspension markers if coming from PhaseSuspended) and transitions the
// plan to PhaseError so the operator can inspect the stuck Job and retry revert.
func (s *revertState) OnDeadline(ctx context.Context) (StateResult, error) {
	plan := s.plan()
	sourcePhase := plan.Status.Phase
	log := s.Log.WithName("revert").WithValues("plan", s.Key.String(), "phase", sourcePhase)
	log.Info("revert drain timeout expired with active shutdown jobs, transitioning to PhaseError")

	var partialShutdown *hibernatorv1alpha1.ExecutionOperationSummary
	if hasExecutionProgress(plan) {
		partialShutdown = BuildOperationSummary(s.Clock, plan, hibernatorv1alpha1.OperationHibernate)
	}

	orig := plan.DeepCopy()
	changed := false
	if _, exists := plan.Annotations[wellknown.AnnotationRevert]; exists {
		delete(plan.Annotations, wellknown.AnnotationRevert)
		changed = true
	}
	if sourcePhase == hibernatorv1alpha1.PhaseSuspended {
		if plan.Spec.Suspend {
			plan.Spec.Suspend = false
			changed = true
		}
		for _, key := range []string{
			wellknown.AnnotationSuspendUntil,
			wellknown.AnnotationSuspendReason,
			wellknown.AnnotationSuspendedAtPhase,
		} {
			if _, exists := plan.Annotations[key]; exists {
				delete(plan.Annotations, key)
				changed = true
			}
		}
	}
	if changed {
		if err := s.patchAndPreserveStatus(ctx, plan, client.MergeFrom(orig)); err != nil {
			return StateResult{}, fmt.Errorf("failed to clear revert annotation on drain timeout: %w", err)
		}
	}

	currentCycleID := plan.Status.CurrentCycleID
	now := s.Clock.Now()
	errMsg := fmt.Sprintf("revert drain timeout: in-flight shutdown jobs did not finish within %s; inspect runner jobs and retry revert", wellknown.TimeoutTransitionToSuspended)

	s.Statuses.PlanStatuses.Send(statusmanager.Update[*hibernatorv1alpha1.HibernatePlan]{
		NamespacedName: s.Key,
		Resource:       plan,
		Mutator: statusmanager.MutatorFunc[*hibernatorv1alpha1.HibernatePlan](func(p *hibernatorv1alpha1.HibernatePlan) {
			p.Status.Phase = hibernatorv1alpha1.PhaseError
			p.Status.ErrorMessage = errMsg
			p.Status.OperationTrigger = ""
			p.Status.LastTransitionTime = ptr.To(metav1.NewTime(now))
			if partialShutdown != nil && currentCycleID != "" {
				cycleIdx := findOrAppendCycle(&p.Status, currentCycleID)
				p.Status.ExecutionHistory[cycleIdx].ShutdownExecution = partialShutdown
				pruneCycleHistory(&p.Status)
			}
		}),
		PostHook: chainHooks(
			s.notifyHook(hibernatorv1alpha1.EventFailure, func(p *hibernatorv1alpha1.HibernatePlan) notification.Payload {
				return buildPayload(p, hibernatorv1alpha1.EventFailure, s.Clock.Now)
			}),
			s.phaseChangePostHook(sourcePhase),
		),
	})

	return StateResult{Requeue: true}, nil
}

// clearSuspensionForRevert removes suspension markers before transitioning out of
// PhaseSuspended. Only clears Spec.Suspend when it was true, leaving spec untouched
// on annotation-only suspensions (preserving GitOps compatibility).
func (s *revertState) clearSuspensionForRevert(ctx context.Context, log logr.Logger, plan *hibernatorv1alpha1.HibernatePlan) error {
	orig := plan.DeepCopy()
	changed := false
	if plan.Spec.Suspend {
		plan.Spec.Suspend = false
		changed = true
	}
	for _, key := range []string{
		wellknown.AnnotationSuspendUntil,
		wellknown.AnnotationSuspendReason,
		wellknown.AnnotationSuspendedAtPhase,
	} {
		if _, exists := plan.Annotations[key]; exists {
			delete(plan.Annotations, key)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	log.Info("clearing suspension markers before revert transition")
	return s.patchAndPreserveStatus(ctx, plan, client.MergeFrom(orig))
}
