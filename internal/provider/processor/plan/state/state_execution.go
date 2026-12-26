/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/samber/lo"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/clock"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/metrics"
	"github.com/ardikabs/hibernator/internal/provider/jobdiag"
	statusmanager "github.com/ardikabs/hibernator/internal/provider/status"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/ardikabs/hibernator/pkg/executorparams"
	"github.com/ardikabs/hibernator/pkg/k8sutil"
)

// ---------------------------------------------------------------------------
// Stage execution
// ---------------------------------------------------------------------------

// execute executes the given operation (hibernatorv1alpha1.OperationHibernate or hibernatorv1alpha1.OperationWakeUp)
// starting from the current stage index in the plan status.
func (s *state) execute(
	ctx context.Context,
	log logr.Logger,
	operation hibernatorv1alpha1.PlanOperation,
	reverse bool,
	onAdvanceStageCallback func(int),
	onFinalizeCallback func(context.Context, scheduler.ExecutionPlan),
) (StateResult, error) {
	plan := s.plan()

	// Build effective plan with execution overrides applied.
	// The effective plan is a deep copy; the original plan is never modified.
	// Execution logic uses the effective plan for spec-related decisions (strategy, targets, behavior).
	// Status mutations are still applied to the original plan via PlanStatuses.Send.
	// When a PlanSnapshot exists for the current cycle, it is used instead of
	// rebuilding from live exceptions, ensuring mid-cycle stability.
	effectivePlan := s.effectivePlan(plan)

	jobs, err := s.getCurrentCycleJobs(ctx, effectivePlan)
	if err != nil {
		log.Error(err, "failed to get current cycle jobs")
		return StateResult{}, err
	}
	log.V(1).Info("job list fetched", "operation", operation, "jobCount", len(jobs))

	s.updateExecutionStatuses(ctx, log, effectivePlan, jobs)

	// Runtime validation: validate execution overrides before dispatching any jobs.
	// This is the second validation layer (webhook is the first) that catches
	// force-applied exceptions or plan changes after exception creation.
	if effectivePlan.Status.CurrentStageIndex == 0 {
		if err := s.validateRuntimeOverrides(ctx, log, effectivePlan); err != nil {
			log.Error(err, "runtime validation of execution overrides failed")
			return StateResult{}, AsPlanError(fmt.Errorf("runtime validation failed: %w", err))
		}
	}

	execPlan, err := s.buildExecutionPlan(effectivePlan, reverse)
	if err != nil {
		return StateResult{}, AsPlanError(fmt.Errorf("failed to build execution plan: %w", err))
	}

	log.V(1).Info("execution plan built",
		"totalStages", len(execPlan.Stages),
		"currentStageIndex", effectivePlan.Status.CurrentStageIndex)

	if effectivePlan.Status.CurrentStageIndex >= len(execPlan.Stages) {
		onFinalizeCallback(ctx, execPlan)
		return StateResult{}, nil
	}

	targetStage := execPlan.Stages[effectivePlan.Status.CurrentStageIndex]
	stageStatus := GetStageStatus(log, effectivePlan, targetStage)

	log.V(1).Info("current stage status",
		"stageIndex", effectivePlan.Status.CurrentStageIndex,
		"targets", targetStage.Targets,
		"allTerminal", stageStatus.AllTerminal,
		"completedCount", stageStatus.CompletedCount,
		"failedCount", stageStatus.FailedCount)

	if stageStatus.AllTerminal {
		log.Info("stage reached terminal state",
			"stageIndex", effectivePlan.Status.CurrentStageIndex,
			"completedCount", stageStatus.CompletedCount,
			"failedCount", stageStatus.FailedCount)

		if stageStatus.FailedCount > 0 &&
			effectivePlan.Spec.Behavior.Mode == hibernatorv1alpha1.BehaviorStrict {
			var failedTargets []string
			for _, exec := range effectivePlan.Status.Executions {
				if exec.State != hibernatorv1alpha1.StateFailed {
					continue
				}

				if slices.Contains(targetStage.Targets, exec.Target) {
					failedTargets = append(failedTargets, exec.Target)
				}
			}
			return StateResult{}, AsPlanError(fmt.Errorf("one or more targets failed: %s", strings.Join(failedTargets, ", ")))
		}

		nextStageIndex := effectivePlan.Status.CurrentStageIndex + 1
		if nextStageIndex < len(execPlan.Stages) {
			log.V(1).Info("advancing to next stage", "currentStage", effectivePlan.Status.CurrentStageIndex, "nextStage", nextStageIndex)
			onAdvanceStageCallback(nextStageIndex)

			targetStage = execPlan.Stages[nextStageIndex]
			return s.executeForStage(ctx, log, effectivePlan, jobs, targetStage, operation)
		}

		onFinalizeCallback(ctx, execPlan)
		return StateResult{}, nil
	}

	if stageStatus.HasPending {
		log.V(1).Info("filling pending slots in current stage", "stageIndex", effectivePlan.Status.CurrentStageIndex, "targetStages", targetStage.Targets)
		return s.executeForStage(ctx, log, effectivePlan, jobs, targetStage, operation)
	}

	return StateResult{RequeueAfter: wellknown.RequeueIntervalDuringStage}, nil
}

// validateRuntimeOverrides performs the second validation layer for execution overrides.
// It is called before dispatching any runner Job in a cycle (when CurrentStageIndex == 0).
// This catches force-applied exceptions or plan changes after exception creation.
// When a PlanSnapshot is present, validation is performed against the snapshot so the
// exception resource does not need to remain present.
//
// NOTE: effective is the effective (override-resolved) plan from effectivePlan,
// not the live base plan. Validation targets are derived from it.
func (s *state) validateRuntimeOverrides(ctx context.Context, log logr.Logger, effective *hibernatorv1alpha1.HibernatePlan) error {
	// WakeUp with a started cycle validates the frozen working set (full list,
	// disabled seeded skipped) — the same targets execute() dispatches.
	if effective.Status.CurrentOperation == hibernatorv1alpha1.OperationWakeUp && len(effective.Status.Executions) > 0 {
		if awake := s.findActiveAwakeOverride(); awake != nil {
			log.V(1).Info("runtime validation of awake override targets", "exception", awake.Name)
		} else {
			log.V(1).Info("runtime validation of frozen wakeup targets")
		}
		return s.validateTargetOverrides(log, effective, effective.Spec.Targets)
	}
	// If a snapshot is locked for this cycle, validate against the snapshot.
	if snap := effective.Status.PlanSnapshot; snap != nil && snap.CycleID == effective.Status.CurrentCycleID {
		log.V(1).Info("runtime validation of locked plan snapshot", "exception", snap.ExceptionName)
		return s.validateTargetOverrides(log, effective, snap.Targets)
	}

	// Find active exception with execution overrides
	var activeException *hibernatorv1alpha1.ScheduleException
	now := s.Clock.Now()

	for i := range s.PlanCtx.Exceptions {
		exc := &s.PlanCtx.Exceptions[i]
		if exc.Status.State != hibernatorv1alpha1.ExceptionStateActive {
			continue
		}
		if exc.Spec.Type.IsAwake() {
			continue
		}
		if !exc.Spec.ValidFrom.Time.Before(now) || !now.Before(exc.Spec.ValidUntil.Time) {
			continue
		}
		if !exc.DeletionTimestamp.IsZero() {
			continue
		}
		if len(exc.Spec.TargetOverrides) > 0 || exc.Spec.ExecutionOverride != nil {
			activeException = exc
			break
		}
	}

	if activeException == nil {
		return nil
	}

	log.V(1).Info("runtime validation of execution overrides", "exception", activeException.Name)
	return s.validateTargetOverrides(log, effective, effective.Spec.Targets)
}

// validateTargetOverrides validates target parameters against the provided targets.
func (s *state) validateTargetOverrides(log logr.Logger, plan *hibernatorv1alpha1.HibernatePlan, targets []hibernatorv1alpha1.Target) error {
	for _, target := range targets {
		if target.Parameters != nil && len(target.Parameters.Raw) > 0 {
			result := executorparams.ValidateParams(target.Type, target.Parameters.Raw)
			if result != nil && result.HasErrors() {
				log.Error(fmt.Errorf("validation errors: %v", result.Errors), "runtime validation failed for target", "targetName", target.Name)
				return fmt.Errorf("target %q: %v", target.Name, strings.Join(result.Errors, "; "))
			}
		}
	}
	log.V(1).Info("runtime validation passed")
	return nil
}

// executeForStage executes the operation for the targets in the given stage.
func (s *state) executeForStage(
	ctx context.Context,
	log logr.Logger,
	plan *hibernatorv1alpha1.HibernatePlan,
	jobs []batchv1.Job,
	stage scheduler.ExecutionStage,
	operation hibernatorv1alpha1.PlanOperation,
) (StateResult, error) {
	runningCount := CountRunningJobsInStage(jobs, stage)
	maxConcurrency := stage.MaxConcurrency
	if maxConcurrency <= 0 {
		maxConcurrency = int32(len(stage.Targets))
	}

	log.V(1).Info("evaluating stage targets for dispatch",
		"targetCount", len(stage.Targets),
		"runningCount", runningCount,
		"maxConcurrency", maxConcurrency)

	isDAG := plan.Spec.Execution.Strategy.Type == hibernatorv1alpha1.StrategyDAG

	jobsCreated := 0
	for _, targetName := range stage.Targets {
		target := FindTarget(plan, targetName)
		if target == nil {
			continue
		}

		// Skip targets already in a terminal state (previously pruned, completed,
		// or skipped by override).
		execStatus := FindExecutionStatus(plan, target.Type, targetName)
		if execStatus != nil && isExecutionTerminal(execStatus.State) {
			continue
		}

		// DAG per-target dependency check: evaluate failed upstream for this specific target.
		if isDAG {
			if failedUpstream := FindFailedUpstream(plan, targetName); len(failedUpstream) > 0 {
				if plan.Spec.Behavior.Mode == hibernatorv1alpha1.BehaviorStrict {
					return StateResult{}, AsPlanError(fmt.Errorf(
						"target %q blocked: upstream dependency %v failed", targetName, failedUpstream))
				}

				// BestEffort: prune this target — mark as aborted so downstream cascades naturally.
				pruneMsg := fmt.Sprintf("Aborted: upstream dependency %v failed", failedUpstream)
				log.Info("aborting target with failed upstream dependency",
					"target", targetName, "failedUpstream", failedUpstream)
				s.pruneTarget(plan, targetName, pruneMsg)
				continue
			}
		}

		if JobExistsForTarget(jobs, targetName, operation, plan.Status.CurrentCycleID) {
			log.V(1).Info("job already exists for target, skipping", "target", targetName)
			continue
		}

		if int32(runningCount+jobsCreated) >= maxConcurrency {
			log.V(1).Info("reached maxConcurrency limit", "maxConcurrency", maxConcurrency)
			break
		}

		log.Info("dispatching job for target", "target", targetName, "operation", operation)
		if err := s.createRunnerJob(ctx, log,
			s.Clock, plan, target, operation,
			s.ExecutorInfra); err != nil {

			log.Error(err, "failed to create runner job", "target", targetName)
			metrics.JobFailuresTotal.WithLabelValues(s.Key.String(), targetName).Inc()

			if plan.Spec.Behavior.Mode == hibernatorv1alpha1.BehaviorStrict && plan.Spec.Behavior.FailFast {
				return StateResult{}, AsPlanError(fmt.Errorf("failed to create job for target %s: %w", targetName, err))
			}
		} else {
			metrics.JobsCreatedTotal.WithLabelValues(s.Key.String(), targetName).Inc()
		}
		jobsCreated++
	}
	return StateResult{RequeueAfter: wellknown.RequeueIntervalDuringStage}, nil
}

// pruneTarget marks a target as StateAborted with an abort message.
// This is used during DAG BestEffort execution to skip targets whose upstream
// dependencies have failed, while allowing independent branches to proceed.
func (s *state) pruneTarget(plan *hibernatorv1alpha1.HibernatePlan, targetName, message string) {
	// Snapshot before mutation so the PostHook can detect the transition.
	prevSnapshot := snapshotExecutionStates(plan.Status.Executions)

	for i := range plan.Status.Executions {
		if plan.Status.Executions[i].Target == targetName {
			plan.Status.Executions[i].State = hibernatorv1alpha1.StateAborted
			plan.Status.Executions[i].Message = message
			break
		}
	}

	s.Statuses.PlanStatuses.Send(statusmanager.Update[*hibernatorv1alpha1.HibernatePlan]{
		NamespacedName: s.Key,
		Resource:       plan,
		Mutator: statusmanager.MutatorFunc[*hibernatorv1alpha1.HibernatePlan](func(p *hibernatorv1alpha1.HibernatePlan) {
			for i := range p.Status.Executions {
				if p.Status.Executions[i].Target == targetName {
					p.Status.Executions[i].State = hibernatorv1alpha1.StateAborted
					p.Status.Executions[i].Message = message
					break
				}
			}
		}),
		PostHook: s.executionProgressPostHook(prevSnapshot),
	})
}

// podReader returns the uncached APIReader when configured, falling back to the
// controller Client (e.g. in unit tests that omit APIReader).
func (s *state) podReader() client.Reader {
	if s.APIReader != nil {
		return s.APIReader
	}
	return s.Client
}

// getCurrentCycleJobs returns the runner Jobs for the current execution cycle of a plan.
// It reads from the API server directly via client.Reader (typically mgr.GetAPIReader())
// to avoid cache staleness that could cause phantom "job missing" resets during
// informer re-list gaps. Deleting jobs (DeletionTimestamp != nil) are excluded.
// Returns nil if the plan has no active cycle.
func (s *state) getCurrentCycleJobs(ctx context.Context, plan *hibernatorv1alpha1.HibernatePlan) ([]batchv1.Job, error) {
	if plan.Status.CurrentCycleID == "" || plan.Status.CurrentOperation == "" {
		return nil, nil
	}
	var jobList batchv1.JobList
	if err := s.podReader().List(ctx, &jobList,
		client.InNamespace(plan.Namespace),
		client.MatchingLabels{
			wellknown.LabelPlan:      plan.Name,
			wellknown.LabelCycleID:   plan.Status.CurrentCycleID,
			wellknown.LabelOperation: string(plan.Status.CurrentOperation),
		},
	); err != nil {
		return nil, err
	}
	active := make([]batchv1.Job, 0, len(jobList.Items))
	for _, job := range jobList.Items {
		if job.DeletionTimestamp != nil {
			continue
		}
		active = append(active, job)
	}
	return active, nil
}

// updateExecutionStatuses updates execution statuses in the plan based on job conditions
// and Pod startup state.
//   - Iterates by execution status (not by job) to preserve ordering.
//   - Skips already-terminal executions so a lingering/deleting Job can never regress status.
//   - Skips stale runner jobs (LabelStaleRunnerJob) and deleting jobs (DeletionTimestamp != nil).
//   - Uses JobComplete/JobFailed conditions rather than Succeeded/Failed counts.
//   - For non-terminal Jobs, inspects the newest owned Pod via jobdiag.InspectStartup:
//     surfaces deterministic waiting diagnostics during startup grace, and fails the target
//     (staling + deleting the stuck Job) once PodStartupTimeout elapses.
//   - Handles GC'd jobs: if no job is found and FinishedAt is set while state is Running,
//     the state is inferred as Completed.
//   - Handles lost jobs: if no job is found, FinishedAt is nil, and state is Running,
//     onJobMissing is called. Once the miss threshold is reached the target is reset to
//     StatePending (clearing LogsRef and JobRef) so executeForStage will re-dispatch a Job.
//   - Sets RestoreConfigMapRef, JobRef, and Attempts fields.
//
// Instead of writing directly to the status sub-resource (which clobbers the worker's
// optimistic in-memory state), this method snapshots Executions before the mutation,
// mutates in-place, and only queues a PlanStatuses.Send when drift is detected.
// This keeps the write path through the StatusWriter — the single point of status
// persistence — and avoids redundant writes on poll ticks where nothing changed.
func (s *state) updateExecutionStatuses(ctx context.Context,
	log logr.Logger,
	plan *hibernatorv1alpha1.HibernatePlan,
	jobs []batchv1.Job,
) {
	prevSnapshot := snapshotExecutionStates(plan.Status.Executions)
	log.V(1).Info("updating execution statuses", "totalExecutions", len(plan.Status.Executions))

	podStartupTimeout := resolvePodStartupTimeout(s.ExecutorInfra.PodStartupTimeout)

	for i := range plan.Status.Executions {
		exec := &plan.Status.Executions[i]
		log.V(1).Info("processing execution status", "target", exec.Target, "currentState", exec.State, "index", i)

		// Skip executions already in a terminal state so a lingering or deleting Job
		// can never regress status back to Running or Pending.
		if isExecutionTerminal(exec.State) {
			continue
		}

		found := false
		for _, job := range jobs {
			// Skip stale or deleting runner jobs.
			if _, ok := job.Labels[wellknown.LabelStaleRunnerJob]; ok {
				continue
			}
			if job.DeletionTimestamp != nil {
				continue
			}

			targetLabel := job.Labels[wellknown.LabelTarget]
			executorLabel := job.Labels[wellknown.LabelExecutor]
			if exec.Target != targetLabel || exec.Executor != executorLabel {
				continue
			}

			prevState := exec.State

			found = true
			log.V(1).Info("found matching job for target",
				"target", exec.Target,
				"jobName", job.Name,
				"succeeded", job.Status.Succeeded,
				"failed", job.Status.Failed,
				"active", job.Status.Active)

			// Job reappeared — reset consecutive-miss counter.
			if s.Callbacks.OnJobFound != nil {
				s.Callbacks.OnJobFound(exec.Target)
			}

			if exec.StartedAt == nil {
				if job.Status.StartTime != nil {
					exec.StartedAt = job.Status.StartTime
				} else {
					exec.StartedAt = ptr.To(metav1.NewTime(s.Clock.Now()))
				}
			}

			if execID, ok := job.Labels[wellknown.LabelExecutionID]; ok {
				exec.LogsRef = fmt.Sprintf("%s%s", wellknown.ExecutionIDLogPrefix, execID)
			}
			exec.RestoreConfigMapRef = fmt.Sprintf("%s/%s", job.Namespace, restore.GetRestoreConfigMap(plan.Name))
			exec.JobRef = fmt.Sprintf("%s/%s", job.Namespace, job.Name)
			exec.Attempts = job.Status.Failed + job.Status.Succeeded

			terminal := false
			for _, cond := range job.Status.Conditions {
				if cond.Type == batchv1.JobComplete && cond.Status == corev1.ConditionTrue {
					terminal = true
					exec.State = hibernatorv1alpha1.StateCompleted
					if msg := jobdiag.TerminationMessage(ctx, s.podReader(), &job); msg != "" {
						exec.Message = msg
					} else if strings.HasPrefix(exec.Message, "Waiting for pod startup (") {
						exec.Message = fmt.Sprintf("Completed %s operation", plan.Status.CurrentOperation)
					}
					if !cond.LastTransitionTime.IsZero() {
						exec.FinishedAt = cond.LastTransitionTime.DeepCopy()
					} else {
						exec.FinishedAt = ptr.To(metav1.NewTime(s.Clock.Now()))
					}
					break
				}

				if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue {
					terminal = true
					exec.State = hibernatorv1alpha1.StateFailed
					if msg := jobdiag.TerminationMessage(ctx, s.podReader(), &job); msg != "" {
						exec.Message = msg
					} else {
						exec.Message = "runner job failed without a diagnostic message"
					}
					if !cond.LastTransitionTime.IsZero() {
						exec.FinishedAt = cond.LastTransitionTime.DeepCopy()
					} else {
						exec.FinishedAt = ptr.To(metav1.NewTime(s.Clock.Now()))
					}
					break
				}
			}

			if terminal {
				// Emit per-target execution metrics on first transition to a terminal state.
				if prevState != exec.State &&
					(exec.State == hibernatorv1alpha1.StateCompleted || exec.State == hibernatorv1alpha1.StateFailed) {
					s.emitExecutionMetrics(plan.Status.CurrentOperation, exec)
					// Mark job as stale synchronously upon reaching terminal state to
					// eliminate the resurrection race on the next reconcile or restart.
					_ = s.markJobAsStale(ctx, log, job.DeepCopy(), "terminal-state-reached")
				}
				break
			}

			// Non-terminal Job: inspect newest owned Pod startup state.
			startup, err := jobdiag.InspectStartup(ctx, s.podReader(), &job)
			if err != nil {
				log.Error(err, "failed to inspect runner pod startup", "job", job.Name, "target", exec.Target)
				if job.Status.Active > 0 {
					exec.State = hibernatorv1alpha1.StateRunning
					if exec.Message == "" {
						exec.Message = fmt.Sprintf("A %s operation is already in progress", plan.Status.CurrentOperation)
					}
				}
				break
			}

			if !startup.Started {
				startupSince := startup.Since
				// When no Pod exists yet and Kubernetes has not populated job.Status.StartTime,
				// anchor to exec.StartedAt (stamped with s.Clock) so apiserver/controller clock
				// skew (or fakeClock stepping in envtest) cannot prematurely time out a freshly
				// dispatched Job on its very first observation.
				if startup.Reason == "PodCreationPending" && job.Status.StartTime == nil && exec.StartedAt != nil {
					startupSince = exec.StartedAt.Time
				}
				if !startupSince.IsZero() && s.Clock.Since(startupSince) >= podStartupTimeout {
					log.Info("runner pod exceeded startup timeout, failing execution and deleting job",
						"target", exec.Target,
						"job", job.Name,
						"timeout", podStartupTimeout,
						"diagnostic", startup.Diagnostic())

					staleJob := job.DeepCopy()
					staleErr := s.markJobAsStale(ctx, log, staleJob, "pod-startup-timeout")
					delErr := s.Delete(ctx, staleJob, client.PropagationPolicy(metav1.DeletePropagationBackground))
					if apierrors.IsNotFound(delErr) {
						delErr = nil
					} else if delErr != nil {
						log.Error(delErr, "failed to delete stuck runner job after startup timeout", "job", job.Name, "target", exec.Target)
					}

					if staleErr != nil && delErr != nil {
						log.Error(staleErr, "failed both to mark stale and delete stuck runner job, deferring failure to next poll tick",
							"job", job.Name, "target", exec.Target)
						break
					}

					exec.State = hibernatorv1alpha1.StateFailed
					exec.FinishedAt = ptr.To(metav1.NewTime(s.Clock.Now()))
					exec.Message = fmt.Sprintf("pod startup timeout (%s): %s", podStartupTimeout, startup.Diagnostic())
					s.emitExecutionMetrics(plan.Status.CurrentOperation, exec)
				} else {
					exec.Message = fmt.Sprintf("Waiting for pod startup (%s)", startup.Diagnostic())
					if job.Status.Active > 0 {
						exec.State = hibernatorv1alpha1.StateRunning
					}
				}
				break
			}

			if job.Status.Active > 0 {
				exec.State = hibernatorv1alpha1.StateRunning
				exec.Message = fmt.Sprintf("A %s operation is already in progress", plan.Status.CurrentOperation)
			}
			break
		}

		// GC'd job handling: if no job is found but FinishedAt is set and state is still
		// Running, infer completion. The job completed and was garbage-collected by TTL.
		if !found {
			if exec.FinishedAt != nil && exec.State == hibernatorv1alpha1.StateRunning {
				exec.State = hibernatorv1alpha1.StateCompleted
				log.V(1).Info("inferred completed state for execution (job GC'd)", "target", exec.Target)
			} else if exec.FinishedAt == nil && exec.State == hibernatorv1alpha1.StateRunning {
				// Job missing while still in-flight — track consecutive misses.
				// Once the threshold is reached the target is reset to StatePending so
				// executeForStage will re-dispatch a replacement runner Job. Clear LogsRef
				// and JobRef so awaitExecutionDrain does not hang on stale references.
				if s.Callbacks.OnJobMissing != nil && s.Callbacks.OnJobMissing(exec.Target) {
					exec.State = hibernatorv1alpha1.StatePending
					exec.LogsRef = ""
					exec.JobRef = ""
					log.Info("consecutive job-miss threshold reached, resetting target to pending for re-dispatch", "target", exec.Target)
				} else {
					log.V(1).Info("job not found for running target, tracking consecutive misses", "target", exec.Target)
				}
			} else if exec.FinishedAt == nil && exec.State == hibernatorv1alpha1.StatePending && (exec.LogsRef != "" || exec.JobRef != "") {
				exec.LogsRef = ""
				exec.JobRef = ""
				log.Info("job not found for pending target with stale references, clearing LogsRef and JobRef", "target", exec.Target)
			} else {
				log.V(1).Info("no job found for execution", "target", exec.Target, "currentState", exec.State)
			}
		}
	}

	// Only queue a status write if execution statuses actually changed.
	// This avoids flooding the StatusWriter on every poll tick when jobs
	// haven't progressed, while still capturing incremental changes
	// (state transitions, attempt bumps, JobRef/LogsRef assignment).
	if !executionStatesEqual(prevSnapshot, plan.Status.Executions) {
		executions := make([]hibernatorv1alpha1.ExecutionStatus, len(plan.Status.Executions))
		copy(executions, plan.Status.Executions)

		s.Statuses.PlanStatuses.Send(statusmanager.Update[*hibernatorv1alpha1.HibernatePlan]{
			NamespacedName: s.Key,
			Resource:       s.plan(),
			Mutator: statusmanager.MutatorFunc[*hibernatorv1alpha1.HibernatePlan](func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Status.Executions = executions
			}),
			PostHook: s.executionProgressPostHook(prevSnapshot),
		})
	}
}

func (s *state) emitExecutionMetrics(operation hibernatorv1alpha1.PlanOperation, exec *hibernatorv1alpha1.ExecutionStatus) {
	status := "success"
	if exec.State == hibernatorv1alpha1.StateFailed {
		status = "failed"
	}
	metrics.ExecutionTotal.WithLabelValues(s.Key.String(), string(operation), exec.Executor, status).Inc()
	if exec.StartedAt != nil && exec.FinishedAt != nil {
		duration := exec.FinishedAt.Sub(exec.StartedAt.Time).Seconds()
		metrics.ExecutionDuration.WithLabelValues(s.Key.String(), string(operation), exec.Executor, status).Observe(duration)
	}
}

// markJobAsStale patches the job with the stale label to prevent it from being
// re-associated with execution status on subsequent reconciles or restarts.
func (s *state) markJobAsStale(ctx context.Context, log logr.Logger, job *batchv1.Job, reason string) error {
	patch := client.MergeFrom(job.DeepCopy())

	if job.Labels == nil {
		job.Labels = make(map[string]string)
	}

	job.Labels[wellknown.LabelStaleRunnerJob] = "true"
	job.Labels[wellknown.LabelStaleReasonRunnerJob] = reason

	if err := s.Patch(ctx, job, patch); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		log.Error(err, "failed to mark job as stale", "job", job.Name, "reason", reason)
		return err
	}
	log.V(1).Info("marked job as stale", "job", job.Name, "reason", reason)
	return nil
}

func resolveJobActiveDeadline(d time.Duration) time.Duration {
	if d <= 0 {
		return wellknown.DefaultJobActiveDeadline
	}
	return d
}

func resolvePodStartupTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return wellknown.DefaultPodStartupTimeout
	}
	return d
}

func resolveRunnerTimeout(activeDeadline time.Duration) time.Duration {
	if activeDeadline <= 0 {
		return activeDeadline
	}
	grace := min(wellknown.RunnerDeadlineGrace, (activeDeadline / 4).Truncate(time.Second))
	return activeDeadline - grace
}

// buildExecutionPlan creates a scheduler.ExecutionPlan from the plan's strategy.
func (s *state) buildExecutionPlan(plan *hibernatorv1alpha1.HibernatePlan, reverse bool) (scheduler.ExecutionPlan, error) {
	strategy := plan.Spec.Execution.Strategy
	maxConcurrency := ptr.Deref(strategy.MaxConcurrency, 0)

	targets := lo.Map(plan.Spec.Targets, func(t hibernatorv1alpha1.Target, _ int) string {
		return t.Name
	})

	var (
		execPlan scheduler.ExecutionPlan
		err      error
	)

	switch strategy.Type {
	case hibernatorv1alpha1.StrategySequential:
		execPlan = s.Planner.PlanSequential(ReverseIf(reverse, targets))
	case hibernatorv1alpha1.StrategyParallel:
		execPlan = s.Planner.PlanParallel(ReverseIf(reverse, targets), maxConcurrency)
	case hibernatorv1alpha1.StrategyStaged:
		stages := lo.Map(strategy.Stages, func(s hibernatorv1alpha1.Stage, _ int) scheduler.Stage {
			return scheduler.Stage{
				Name:           s.Name,
				Parallel:       s.Parallel,
				MaxConcurrency: ptr.Deref(s.MaxConcurrency, 0),
				Targets:        s.Targets,
			}
		})

		execPlan = s.Planner.PlanStaged(ReverseIf(reverse, stages), maxConcurrency)
	case hibernatorv1alpha1.StrategyDAG:
		deps := lo.Map(strategy.Dependencies, func(d hibernatorv1alpha1.Dependency, _ int) scheduler.Dependency {
			return scheduler.Dependency{
				From: lo.Ternary(reverse, d.To, d.From),
				To:   lo.Ternary(reverse, d.From, d.To),
			}
		})

		execPlan, err = s.Planner.PlanDAG(targets, deps, maxConcurrency)
		if err != nil {
			return scheduler.ExecutionPlan{}, fmt.Errorf("build DAG execution plan: %w", err)
		}
	default:
		return scheduler.ExecutionPlan{}, fmt.Errorf("unknown strategy type: %s", strategy.Type)
	}

	return execPlan, nil
}

// CreateRunnerJob creates a Kubernetes Job for executing a target.
func (s *state) createRunnerJob(ctx context.Context, log logr.Logger, clk clock.Clock,
	plan *hibernatorv1alpha1.HibernatePlan,
	target *hibernatorv1alpha1.Target,
	operation hibernatorv1alpha1.PlanOperation,
	infra ExecutorInfra) error {

	ts := fmt.Sprintf("%d", clk.Now().Unix())
	baseID := fmt.Sprintf("%s-%s", plan.Name, target.Name)
	maxBaseLen := 63 - len(ts) - 1
	executionID := fmt.Sprintf("%s-%s", k8sutil.ShortenName(baseID, maxBaseLen), ts)

	var paramsJSON []byte
	if target.Parameters != nil {
		paramsJSON = target.Parameters.Raw
	}

	backoffLimit := int32(wellknown.DefaultJobBackoffLimit)
	ttlSeconds := int32(wellknown.DefaultJobTTLSeconds)
	tokenExpiration := int64(wellknown.StreamTokenExpirationSeconds)
	activeDeadline := resolveJobActiveDeadline(infra.JobActiveDeadline)
	activeDeadlineSeconds := max(int64(activeDeadline.Seconds()), 1)
	runnerTimeout := resolveRunnerTimeout(activeDeadline)

	if infra.RunnerServiceAccount == "" {
		infra.RunnerServiceAccount = "hibernator-runner"
	}
	if infra.RunnerImage == "" {
		infra.RunnerImage = wellknown.RunnerImage
	}

	connectorNamespace := target.ConnectorRef.Namespace
	if connectorNamespace == "" {
		connectorNamespace = plan.Namespace
	}

	generateNameBase := fmt.Sprintf("%s-%s", plan.Name, target.Name)
	generateName := fmt.Sprintf("runner-%s-", k8sutil.ShortenName(generateNameBase, 50))

	envVars := []corev1.EnvVar{
		{Name: "POD_NAMESPACE", Value: plan.Namespace},
		{Name: "HIBERNATOR_EXECUTION_ID", Value: executionID},
		{Name: "HIBERNATOR_CYCLE_ID", Value: plan.Status.CurrentCycleID},
		{Name: "HIBERNATOR_CONTROL_PLANE_ENDPOINT", Value: infra.ControlPlaneEndpoint},
		{Name: "HIBERNATOR_USE_TLS", Value: "false"},
		{Name: "HIBERNATOR_GRPC_ENDPOINT", Value: fmt.Sprintf("%s:9444", infra.ControlPlaneEndpoint)},
		{Name: "HIBERNATOR_WEBSOCKET_ENDPOINT", Value: fmt.Sprintf("ws://%s:8082", infra.ControlPlaneEndpoint)},
		{Name: "HIBERNATOR_HTTP_CALLBACK_ENDPOINT", Value: fmt.Sprintf("http://%s:8082", infra.ControlPlaneEndpoint)},
		{Name: "HIBERNATOR_TARGET_PARAMS", Value: string(paramsJSON)},
		{Name: "HIBERNATOR_CONNECTOR_KIND", Value: target.ConnectorRef.Kind},
		{Name: "HIBERNATOR_CONNECTOR_NAME", Value: target.ConnectorRef.Name},
		{Name: "HIBERNATOR_CONNECTOR_NAMESPACE", Value: connectorNamespace},
	}
	if operation == hibernatorv1alpha1.OperationWakeUp && hasAwakeParamOverride(s.findActiveAwakeOverride(), target.Name) {
		envVars = append(envVars, corev1.EnvVar{Name: "HIBERNATOR_PARTIAL_WAKEUP", Value: "true"})
	}

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: generateName,
			Namespace:    plan.Namespace,
			Labels: map[string]string{
				wellknown.LabelCycleID:     plan.Status.CurrentCycleID,
				wellknown.LabelOperation:   string(operation),
				wellknown.LabelPlan:        plan.Name,
				wellknown.LabelExecutionID: executionID,
				wellknown.LabelExecutor:    target.Type,
				wellknown.LabelTarget:      target.Name,
				wellknown.LabelPartOf:      wellknown.AppName,
			},
			Annotations: map[string]string{
				wellknown.AnnotationPlan:   plan.Name,
				wellknown.AnnotationTarget: target.Name,
			},
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoffLimit,
			TTLSecondsAfterFinished: &ttlSeconds,
			ActiveDeadlineSeconds:   ptr.To(activeDeadlineSeconds),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						wellknown.LabelCycleID:     plan.Status.CurrentCycleID,
						wellknown.LabelOperation:   string(operation),
						wellknown.LabelPlan:        plan.Name,
						wellknown.LabelExecutionID: executionID,
						wellknown.LabelExecutor:    target.Type,
						wellknown.LabelTarget:      target.Name,
						wellknown.LabelPartOf:      wellknown.AppName,
					},
					Annotations: map[string]string{
						wellknown.AnnotationPlan:   plan.Name,
						wellknown.AnnotationTarget: target.Name,
					},
				},
				Spec: corev1.PodSpec{
					RestartPolicy:      corev1.RestartPolicyNever,
					ServiceAccountName: infra.RunnerServiceAccount,
					Containers: []corev1.Container{
						{
							Name:      "runner",
							Image:     infra.RunnerImage,
							Resources: infra.Resources,
							Args: []string{
								"--operation", string(operation),
								"--target", target.Name,
								"--target-type", target.Type,
								"--plan", plan.Name,
								"--timeout", runnerTimeout.String(),
							},
							Env: envVars,
							VolumeMounts: []corev1.VolumeMount{
								{
									Name:      "stream-token",
									MountPath: "/var/run/secrets/stream",
									ReadOnly:  true,
								},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: "stream-token",
							VolumeSource: corev1.VolumeSource{
								Projected: &corev1.ProjectedVolumeSource{
									Sources: []corev1.VolumeProjection{
										{
											ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
												Audience:          wellknown.StreamTokenAudience,
												ExpirationSeconds: &tokenExpiration,
												Path:              "token",
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	if err := controllerutil.SetControllerReference(plan, job, s.Scheme); err != nil {
		return fmt.Errorf("set owner reference: %w", err)
	}

	log.V(1).Info("creating runner job", "target", target.Name, "operation", operation, "jobName", generateName)
	return s.Create(ctx, job)
}
