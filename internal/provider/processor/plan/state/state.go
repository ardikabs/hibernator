/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/message"
	"github.com/ardikabs/hibernator/internal/notification"
	statusmanager "github.com/ardikabs/hibernator/internal/provider/status"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// StateResult carries the timer directives a handler returns to the worker.
// The worker applies these after each Handle or OnDeadline call.
//
// Timer contract:
//
//	Requeue        — cancels BOTH timers and immediately re-invokes handle().
//	                 Signals "this phase is done": any active watchdog (TimeoutAfter)
//	                 is no longer relevant and must not fire on the next phase.
//	                 The next phase arms its own timers via its first Handle() call.
//
//	RequeueAfter   — resets the poll timer to fire after d.
//	                 Zero cancels the poll timer (no future poll tick).
//
//	TimeoutAfter   — arms a one-shot max-lifetime timer FROM THE FIRST CALL (idempotent).
//	                 Safe to return on every poll tick — only the first value takes effect
//	                 while the timer is already running. Scoped to the current phase:
//	                 cancelled automatically when Requeue is returned.
//	                 Zero cancels any active timeout timer.
//
//	DeadlineAfter  — sets or resets the deadline timer to fire after d from now, always
//	                 replacing any previously active deadline. Use for precise
//	                 schedule-driven wake-ups where the target time is recomputed on
//	                 each delivery (e.g. suspend-until).
//	                 Zero cancels any active deadline timer.
//
//	All zero       — cancels ALL timers. The handler is signalling "go quiet":
//	                 no further polling or deadline will fire until the next slot delivery.
type StateResult struct {
	// Requeue cancels both timers and immediately re-invokes handle().
	// Signals "this phase is done" — the active watchdog (TimeoutAfter) is cancelled
	// so it cannot fire unexpectedly on the next phase, which arms its own timers.
	Requeue bool

	// RequeueAfter resets the poll timer to fire after d.
	// Zero cancels the poll timer — no future poll tick will fire.
	RequeueAfter time.Duration

	// TimeoutAfter arms a one-shot max-lifetime timer if not already active
	// (idempotent / arm-once). Safe to include on every poll tick.
	// Zero cancels any active timeout timer.
	TimeoutAfter time.Duration

	// DeadlineAfter sets (or resets) the deadline timer to fire after d from now,
	// always replacing any previously set deadline.
	// Zero cancels any active deadline timer.
	DeadlineAfter time.Duration
}

// PlanError wraps an error to indicate a plan-level failure. When a handler
// returns a PlanError from Handle or OnDeadline, the default OnError
// implementation transitions the plan to PhaseError. Use AsPlanError to
// create one; detection is done with errors.As.
type PlanError struct{ cause error }

func (e *PlanError) Error() string { return e.cause.Error() }
func (e *PlanError) Unwrap() error { return e.cause }

// AsPlanError wraps err as a plan-level error. OnError will ingest it into
// the Plan's status and move the plan to PhaseError. Use this in Handle or
// OnDeadline when the failure reflects a problem with the plan itself, not
// a transient infrastructure issue.
func AsPlanError(err error) error {
	if err == nil {
		return nil
	}
	return &PlanError{cause: err}
}

// Handler is the interface each phase-specific handler must implement.
type Handler interface {
	// Handle is invoked on every normal reconcile tick: slot delivery and poll
	// timer fire. It drives the plan forward for its current phase and returns
	// a StateResult that tells the worker how to schedule the next wake-up.
	// A non-nil error is forwarded to OnError after the StateResult is applied.
	Handle(ctx context.Context) (StateResult, error)

	// OnDeadline is invoked when the deadline timer fires. Semantics are
	// identical to Handle but signal that a time-bound operation (e.g. a
	// suspend-until window or an execution drain timeout) has expired.
	// Handlers that do not care about deadlines inherit a no-op from *state.
	OnDeadline(ctx context.Context) (StateResult, error)

	// OnError is called by the worker as a side-effect when Handle or OnDeadline
	// returns a non-nil error. It decides only what to write to the Plan (e.g.
	// transition to PhaseError for a PlanError, or just log for transient failures).
	// Timer/requeue directives are owned by the StateResult already returned from
	// Handle or OnDeadline — OnError does not influence them.
	OnError(ctx context.Context, err error) StateResult
}

// HandlerFunc is an adapter that allows plain functions to satisfy Handler.
type HandlerFunc func(ctx context.Context, onDeadline bool) (StateResult, error)

func (f HandlerFunc) Handle(ctx context.Context) (StateResult, error) { return f(ctx, false) }

func (f HandlerFunc) OnDeadline(ctx context.Context) (StateResult, error) { return f(ctx, true) }

// OnError implements Handler for HandlerFunc. HandlerFunc shims are thin
// infrastructure wrappers whose callers already log the error inside the
// closure before returning it, so no further action is needed here.
func (f HandlerFunc) OnError(_ context.Context, _ error) StateResult { return StateResult{} }

// New creates a Handler for the given plan context. It constructs a fresh state
// from the provided configuration and dispatches to the phase-appropriate handler.
// Returns nil for unrecognised phases.
//
// The caller (Worker) is responsible for supplying a fresh Config on every
// handle() call. Because planCtx.Plan is the same pointer stored in the worker's
// cachedCtx, mutations to Plan.Status.* inside handlers propagate back to the
// worker's optimistic view automatically.
func New(key types.NamespacedName, planCtx *message.PlanContext, cfg *Config) Handler {
	if planCtx == nil || planCtx.Plan == nil {
		return nil
	}
	s := newState(key, planCtx, cfg)
	return selectHandler(s)
}

// newState constructs a private state value from the given key, plan context, and config.
func newState(key types.NamespacedName, planCtx *message.PlanContext, cfg *Config) *state {
	return &state{
		Key:            key,
		PlanCtx:        planCtx,
		Log:            cfg.Log,
		Infrastructure: cfg.Infrastructure,
		ExecutorInfra:  cfg.ExecutorInfra,
		Callbacks:      cfg.Callbacks,
		Planner:        cfg.Planner,
		RestoreManager: cfg.RestoreManager,
		Resources:      cfg.Resources,
		Statuses:       cfg.Statuses,
		Notifier:       cfg.Notifier,
		CostProjector:  cfg.CostProjector,
	}
}

// state holds all context and infrastructure a handler needs for a single
// handle() invocation. It is constructed fresh on each call via newState() and
// is not cached between calls.
//
// Fields are capitalised so they are accessible within the package (e.g. from
// handler types and tests). The type itself is unexported — callers outside the
// package interact only through the Handler interface and the New() factory.
type state struct {
	Infrastructure

	Log            logr.Logger
	Key            types.NamespacedName
	PlanCtx        *message.PlanContext
	ExecutorInfra  ExecutorInfra
	Callbacks      StateCallbacks
	Planner        *scheduler.Planner
	RestoreManager *restore.Manager
	Resources      *message.ControllerResources
	Statuses       *statusmanager.ControllerStatuses
	Notifier       notification.Notifier
	CostProjector  *cost.Projector
}

// Handle is a no-op so that handler types embedding *state inherit a default
// implementation for the Handle method. Handler types with specific logic override it.
func (s *state) Handle(ctx context.Context) (StateResult, error) { return StateResult{}, nil }

// OnDeadline is a no-op so that handler types that do not handle deadline events
// (all except suspendedState) inherit a default do-nothing implementation.
func (s *state) OnDeadline(ctx context.Context) (StateResult, error) { return StateResult{}, nil }

// OnError is the default error handler inherited by all phase handler types that
// embed *state. It classifies the error and acts accordingly:
//   - PlanError: ingested into Plan status via setError; plan transitions to PhaseError.
//   - Any other error: treated as transient; logged only. The caller's StateResult
//     (returned from Handle or OnDeadline) governs whether and when to requeue.
func (s *state) OnError(ctx context.Context, err error) StateResult {
	var pe *PlanError
	if errors.As(err, &pe) {
		s.Log.Info("plan-level error, transitioning to PhaseError", "plan", s.Key, "err", err)
		s.setError(ctx, err)
		return StateResult{Requeue: true}
	}

	s.Log.Info("transient error during handler", "plan", s.Key, "err", err)
	return StateResult{RequeueAfter: wellknown.RequeueIntervalOnTransientError}
}

// patchAndPreserveStatus patches the plan object (typically to update annotations or
// spec fields) while preserving the worker's optimistic in-memory status.
// controller-runtime's Patch deserialises the API server response into the live object,
// which overwrites Status with the server's (potentially stale) version. This helper
// snapshots Status before the patch and restores it afterwards, so that status mutations
// queued via PlanStatuses.Send are never silently reverted.
func (s *state) patchAndPreserveStatus(ctx context.Context, plan *hibernatorv1alpha1.HibernatePlan, patch client.Patch) error {
	savedStatus := plan.Status.DeepCopy()
	if err := s.Patch(ctx, plan, patch); err != nil {
		return err
	}
	plan.Status = *savedStatus
	return nil
}

// plan is a convenience shortcut to the current HibernatePlan.
func (b *state) plan() *hibernatorv1alpha1.HibernatePlan {
	return b.PlanCtx.Plan
}

// findActiveExceptionOverride finds the active non-awake exception carrying
// execution intent for the current plan. See findActiveOverride.
func (s *state) findActiveExceptionOverride() *hibernatorv1alpha1.ScheduleException {
	return s.findActiveOverride(false)
}

// findActiveAwakeOverride finds the active awake exception (including deprecated
// suspend alias) with target overrides. Only awake exceptions with TargetOverrides
// are returned; awake without overrides has no execution impact. See findActiveOverride.
func (s *state) findActiveAwakeOverride() *hibernatorv1alpha1.ScheduleException {
	return s.findActiveOverride(true)
}

// findActiveOverride returns the most recently created active exception matching
// the awake predicate that carries execution intent (target and/or execution
// overrides), or nil. Most-recent-wins keeps overlapping matches deterministic.
// The combined empty-check is exact for both sides: awake can never carry an
// ExecutionOverride (rejected by the webhook), so it reduces to TargetOverrides.
func (s *state) findActiveOverride(wantAwake bool) *hibernatorv1alpha1.ScheduleException {
	now := s.Clock.Now()

	var result *hibernatorv1alpha1.ScheduleException
	for i := range s.PlanCtx.Exceptions {
		exc := &s.PlanCtx.Exceptions[i]
		if exc.Status.State != hibernatorv1alpha1.ExceptionStateActive {
			continue
		}
		if exc.Spec.Type.IsAwake() != wantAwake {
			continue
		}
		if !exc.Spec.ValidFrom.Time.Before(now) || !now.Before(exc.Spec.ValidUntil.Time) {
			continue
		}
		// Skip exceptions being deleted; they should not influence fresh cycles.
		if !exc.DeletionTimestamp.IsZero() {
			continue
		}
		if len(exc.Spec.TargetOverrides) == 0 && exc.Spec.ExecutionOverride == nil {
			continue
		}
		if result == nil || exc.CreationTimestamp.After(result.CreationTimestamp.Time) {
			result = exc
		}
	}

	return result
}

// applyParameterOverrides returns a copy of base with parameter replacements
// applied. Disabled entries are ignored here: disabled targets stay in the plan
// and are seeded instantly-completed at transition (D1), so strategy artifacts
// (DAG edges, stage membership) always resolve. Unlisted targets and unlisted
// fields follow the base spec as-is. Unknown target names are skipped.
func applyParameterOverrides(base []hibernatorv1alpha1.Target, overrides []hibernatorv1alpha1.TargetOverride, log logr.Logger) []hibernatorv1alpha1.Target {
	effective := append([]hibernatorv1alpha1.Target(nil), base...)
	targetMap := make(map[string]*hibernatorv1alpha1.Target, len(effective))
	for i := range effective {
		targetMap[effective[i].Name] = &effective[i]
	}
	for _, o := range overrides {
		if o.Disabled {
			continue
		}
		target, ok := targetMap[o.TargetName]
		if !ok {
			log.V(1).Info("target override references non-existent target, skipping", "targetName", o.TargetName)
			continue
		}
		if o.Parameters != nil {
			target.Parameters = o.Parameters
			log.V(1).Info("applied parameter override", "targetName", o.TargetName)
		}
	}
	return effective
}

// isDisabled reports whether overrides disable the named target.
// Linear scan is deliberate: target lists are single-digit and this keeps
// the predicate trivially reviewable next to its only callers.
func isDisabled(overrides []hibernatorv1alpha1.TargetOverride, name string) bool {
	for _, o := range overrides {
		if o.TargetName == name && o.Disabled {
			return true
		}
	}
	return false
}

// hasAwakeParamOverride reports whether exc overrides parameters (without
// disabling) for targetName. A wakeup running with overridden parameters may
// only restore a subset of the target's baseline resources, so its restore
// entry must stay live and locked to the current cycle until a full baseline
// wakeup completes.
func hasAwakeParamOverride(exc *hibernatorv1alpha1.ScheduleException, targetName string) bool {
	if exc == nil {
		return false
	}
	for _, o := range exc.Spec.TargetOverrides {
		if o.TargetName == targetName && !o.Disabled && o.Parameters != nil && len(o.Parameters.Raw) > 0 {
			return true
		}
	}
	return false
}

// buildExecutionsWithSeededSkips builds ExecutionStatus entries for a transition.
// Disabled targets are seeded StateSkipped ("virtually succeeded") so strategy
// artifacts stay whole and stages can complete without dispatching jobs for them.
func buildExecutionsWithSeededSkips(targetList []hibernatorv1alpha1.Target, overrides []hibernatorv1alpha1.TargetOverride, excName, pendingMsg string) []hibernatorv1alpha1.ExecutionStatus {
	executions := make([]hibernatorv1alpha1.ExecutionStatus, len(targetList))
	for i, t := range targetList {
		if excName != "" && isDisabled(overrides, t.Name) {
			executions[i] = hibernatorv1alpha1.ExecutionStatus{
				Target:   t.Name,
				Executor: t.Type,
				State:    hibernatorv1alpha1.StateSkipped,
				Message:  fmt.Sprintf("Skipped: disabled by exception %s", excName),
			}
			continue
		}
		executions[i] = hibernatorv1alpha1.ExecutionStatus{
			Target:   t.Name,
			Executor: t.Type,
			State:    hibernatorv1alpha1.StatePending,
			Message:  pendingMsg,
		}
	}
	return executions
}

// freezeToExecutions locks the full cycle intent to the frozen Status.Executions:
// membership plus the snapshot's Execution/Behavior when the snapshot belongs to
// this cycle. Stages, ordering, and executions can never disagree mid-cycle.
func freezeToExecutions(effective *hibernatorv1alpha1.HibernatePlan, plan *hibernatorv1alpha1.HibernatePlan) *hibernatorv1alpha1.HibernatePlan {
	executions := plan.Status.Executions
	if len(executions) == 0 {
		return effective
	}
	if snap := plan.Status.PlanSnapshot; snap != nil && snap.CycleID == plan.Status.CurrentCycleID {
		effective.Spec.Execution = snap.Execution
		effective.Spec.Behavior = snap.Behavior
	}
	keep := make(map[string]bool, len(executions))
	for _, e := range executions {
		keep[e.Target] = true
	}
	kept := effective.Spec.Targets[:0]
	for _, t := range effective.Spec.Targets {
		if keep[t.Name] {
			kept = append(kept, t)
		}
	}
	effective.Spec.Targets = kept
	return effective
}

// effectivePlan returns the plan to use for execution.
// Precedence is intentionally flat and ordered — read top to bottom:
//  1. WakeUp + live awake override → awake params, frozen to executions.
//  2. WakeUp + started cycle, exception gone → frozen executions, base params.
//  3. Snapshot for this cycle → locked hibernate intent.
//  4. Live replace overrides → fresh intent.
//  5. Base plan.
//
// Splitting these branches further would scatter the precedence; keep them here.
func (s *state) effectivePlan(plan *hibernatorv1alpha1.HibernatePlan) *hibernatorv1alpha1.HibernatePlan {
	if plan.Status.CurrentOperation == hibernatorv1alpha1.OperationWakeUp {
		if awake := s.findActiveAwakeOverride(); awake != nil {
			log := s.Log.WithValues("plan", s.Key.String(), "exception", awake.Name)
			log.V(1).Info("applying awake parameter overrides for wakeup")
			effective := plan.DeepCopy()
			effective.Spec.Targets = applyParameterOverrides(effective.Spec.Targets, awake.Spec.TargetOverrides, log)
			return freezeToExecutions(effective, plan)
		}
		if len(plan.Status.Executions) > 0 {
			// Exception expired/deleted mid-wakeup: run the frozen execution set
			// with base params instead of stranding the cycle.
			return freezeToExecutions(plan.DeepCopy(), plan)
		}
	}
	if snap := plan.Status.PlanSnapshot; snap != nil && snap.CycleID == plan.Status.CurrentCycleID {
		log := s.Log.WithValues("plan", s.Key.String(), "cycleID", snap.CycleID)
		log.V(1).Info("using locked plan snapshot for execution", "exception", snap.ExceptionName)
		effective := plan.DeepCopy()
		effective.Spec.Targets = snap.Targets
		effective.Spec.Execution = snap.Execution
		effective.Spec.Behavior = snap.Behavior
		return effective
	}
	if ep := s.buildEffectivePlan(plan); ep != nil {
		return ep
	}
	return plan
}

// buildEffectivePlan creates a copy of the plan with execution overrides applied.
// The returned plan is a deep copy; the original plan is never modified.
// If no active exception has execution overrides, returns nil.
func (s *state) buildEffectivePlan(plan *hibernatorv1alpha1.HibernatePlan) *hibernatorv1alpha1.HibernatePlan {
	activeException := s.findActiveExceptionOverride()
	if activeException == nil {
		return nil
	}

	log := s.Log.WithValues("plan", s.Key.String(), "exception", activeException.Name)
	log.V(1).Info("building effective plan with execution overrides", "type", activeException.Spec.Type)

	// Deep copy the plan so the original is never modified
	effectivePlan := plan.DeepCopy()

	// Apply execution override
	if activeException.Spec.ExecutionOverride != nil {
		override := activeException.Spec.ExecutionOverride
		if override.Strategy != nil {
			effectivePlan.Spec.Execution.Strategy = *override.Strategy
			log.V(1).Info("applied execution strategy override", "strategyType", override.Strategy.Type)
		}
		if override.Behavior != nil {
			effectivePlan.Spec.Behavior = *override.Behavior
			log.V(1).Info("applied behavior override", "mode", override.Behavior.Mode)
		}
	}

	// Apply parameter overrides (as-is merge: unlisted targets untouched;
	// disabled targets stay listed and are seeded skipped at transition).
	if len(activeException.Spec.TargetOverrides) > 0 {
		effectivePlan.Spec.Targets = applyParameterOverrides(effectivePlan.Spec.Targets, activeException.Spec.TargetOverrides, log)
	}

	return effectivePlan
}

// nextStage moves the plan to the next execution stage.
func (b *state) nextStage(nextStageIndex int) {
	plan := b.plan()
	b.Statuses.PlanStatuses.Send(statusmanager.Update[*hibernatorv1alpha1.HibernatePlan]{
		NamespacedName: b.Key,
		Resource:       plan,
		Mutator: statusmanager.MutatorFunc[*hibernatorv1alpha1.HibernatePlan](func(p *hibernatorv1alpha1.HibernatePlan) {
			p.Status.CurrentStageIndex = nextStageIndex
		}),
	})
}

// setError transitions the plan to PhaseError.
func (b *state) setError(_ context.Context, phaseErr error) {
	errMsg := "unknown error"
	if phaseErr != nil {
		errMsg = phaseErr.Error()
	}
	b.Log.V(1).Info("transitioning plan to error state", "error", errMsg)

	plan := b.plan()
	previousPhase := plan.Status.Phase
	b.Statuses.PlanStatuses.Send(statusmanager.Update[*hibernatorv1alpha1.HibernatePlan]{
		NamespacedName: b.Key,
		Resource:       plan,
		Mutator: statusmanager.MutatorFunc[*hibernatorv1alpha1.HibernatePlan](func(p *hibernatorv1alpha1.HibernatePlan) {
			p.Status.Phase = hibernatorv1alpha1.PhaseError
			p.Status.LastTransitionTime = ptr.To(metav1.NewTime(b.Clock.Now()))
			p.Status.ErrorMessage = errMsg
			// For user-intent triggers (Revert, Retry, Override, Restart), clear the trigger
			// to prevent automatic retry loops. The user must re-apply the intent annotation.
			// Schedule-triggered failures are handled separately by recoveryState backoff.
			if p.Status.OperationTrigger != hibernatorv1alpha1.TriggerSchedule {
				p.Status.OperationTrigger = ""
			}
			// Keep PlanSnapshot: PhaseError is still mid-cycle, and retry/resume
			// must continue using the locked exception intent.
		}),
		PostHook: chainHooks(
			b.notifyHook(hibernatorv1alpha1.EventFailure, func(p *hibernatorv1alpha1.HibernatePlan) notification.Payload {
				return buildPayload(p, hibernatorv1alpha1.EventFailure, b.Clock.Now)
			}),
			b.phaseChangePostHook(previousPhase),
		),
	})
}

// awaitExecutionDrain blocks the transition to PhaseSuspended until all in-flight
// targets reach a terminal state. A target is considered in-flight when LogsRef is
// set (assigned at Job dispatch time) and FinishedAt is nil.
//
// On the first call it arms the deadline timer and stashes a sentinel so subsequent
// poll-driven calls skip the arm step. It returns (false, nil) while targets are
// still running (caller should re-queue) or on the first arm cycle, and (true, nil)
// once all targets are terminal (caller should proceed with the suspension write).
// Any API error is returned directly; the poll timer is always reset on error so the
// worker keeps driving the drain.
func (s *state) awaitExecutionDrain(ctx context.Context) (drained bool, result StateResult, err error) {
	log := s.Log.WithName("execution-drain")

	plan := s.plan()
	jobs, err := s.getCurrentCycleJobs(ctx, plan)
	if err != nil {
		return false, StateResult{}, fmt.Errorf("failed to get current cycle jobs: %w", err)
	}

	s.updateExecutionStatuses(ctx, log, plan, jobs)

	hasActiveExecution := false
	countActiveExecution := 0
	for _, exec := range plan.Status.Executions {
		if exec.LogsRef != "" && exec.FinishedAt == nil {
			log.V(1).Info("found active execution", "target", exec.Target)
			hasActiveExecution = true
			countActiveExecution++
		}
	}

	if hasActiveExecution {
		log.Info("suspension requested but executions are still active, waiting for terminal state before suspending",
			"phase", plan.Status.Phase,
			"executions", countActiveExecution,
		)
		return false, StateResult{
			RequeueAfter: wellknown.RequeueIntervalOnExecution,
			TimeoutAfter: wellknown.TimeoutTransitionToSuspended,
		}, nil
	}

	// All targets are terminal — drain complete.
	return true, StateResult{}, nil
}
