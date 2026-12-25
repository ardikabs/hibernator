---
date: December 25, 2026
status: resolved
component: Plan Processor / Runner Jobs
---

# Findings: Runner Jobs Stuck in Non-Terminal Container States Hang HibernatePlan Indefinitely

## Problem Description

When a `HibernatePlan` transitions into an executing phase (`Hibernating` or `WakingUp`) and dispatches a runner `batch/v1.Job`, any infrastructure or pod-startup failure that prevents the runner container from starting—such as `ContainerCreating` (e.g., volume mount or projected ServiceAccount token failure, CNI/sandbox error), `ImagePullBackOff`, `ErrImagePull`, `CreateContainerConfigError`, `InvalidImageName`, `Pending`/`Unschedulable`, or `ResourceQuota` preventing Pod creation—leaves the `HibernatePlan` stuck in its latest operation indefinitely.

Observable impact:
- `HibernatePlan.status.phase` stays in `Hibernating` or `WakingUp` forever.
- `HibernatePlan.status.executions[].state` stays `Running` with the generic message `"A shutdown/wakeup operation is already in progress"` (or stays `Pending` when 0 Pods can be created), hiding the real Kubernetes Pod failure reason from operators and Web UI users.
- Automatic error recovery (`PhaseError` + exponential backoff retries) never triggers, `BestEffort` mode cannot proceed to remaining targets/stages, and failure notifications are never sent.
- Manual intervention (deleting the stuck Job) is required to unblock the plan; if done during a `preSuspension` drain, even manual deletion leaves the plan blocked for up to `TimeoutTransitionToSuspended` (`30m`) because `LogsRef` is not cleared when a missing job is reset to `Pending`.

## Root Cause Analysis

### 1. No `ActiveDeadlineSeconds` or Pod-Startup Guard on Runner Jobs
In `internal/provider/processor/plan/state/state_execution.go` (`createRunnerJob`), runner Jobs set `BackoffLimit: 3` and `TTLSecondsAfterFinished: 3600`, but leave `ActiveDeadlineSeconds` unset (`nil`) and do not pass `--timeout` to the runner container:

```go
Spec: batchv1.JobSpec{
    BackoffLimit:            &backoffLimit,
    TTLSecondsAfterFinished: &ttlSeconds,
    // ActiveDeadlineSeconds is nil -> unbounded lifetime
```

- Kubernetes `BackoffLimit` only counts Pods that reach `Phase: Failed` (container ran and exited non-zero). A Pod stuck in `Pending` (`ContainerCreating`, `ImagePullBackOff`, `CreateContainerConfigError`, `Unschedulable`) keeps `job.Status.Active == 1, Failed == 0, Succeeded == 0` forever and never sets `JobFailed=True`.
- The runner binary's internal `--timeout` (`1h` default in `cmd/runner/app/app.go`) only starts *after* the container process begins running; it never runs if the container never starts.
- In contrast, connector probe Jobs (`internal/provider/connector/job.go`) already set `ActiveDeadlineSeconds = cfg.Timeout + 90s`.

### 2. Unbounded Poll Loop Without Pod-Status Inspection
In `internal/provider/processor/plan/state/state_execution.go`:
- `updateExecutionStatuses` sets `exec.State = StateRunning` and overwrites `exec.Message = "A <op> operation is already in progress"` whenever `job.Status.Active > 0`.
- It only transitions an execution to `StateCompleted` or `StateFailed` when the Job carries `JobComplete=True` or `JobFailed=True`.
- `execute()` returns `StateResult{RequeueAfter: 10s}` with no timeout whenever the stage is non-terminal, polling forever.

### 3. Lost Failure Diagnostics When Container Never Writes `/dev/termination-log`
- `getTerminationMessageFromPod` (`state_execution.go`) only inspects `ContainerStatuses[*].State.Terminated.Message` and `LastTerminationState.Terminated.Message`.
- When a Job fails without the runner writing `/dev/termination-log` (e.g., `DeadlineExceeded`, stuck `ContainerCreating`/`ImagePullBackOff`, `OOMKilled`, `Unschedulable`, or early `newRunner()` init failure), `getTerminationMessageFromPod` returns `""` and `exec.Message` retains `"A <op> operation is already in progress"`.
- Both `state_execution.go` (`getTerminationMessageFromPod`) and `internal/provider/connector/reconciler.go` (`terminationMessage`) also call cached `Client.List` for Pods (triggering a cluster-wide Pod informer cache) instead of `APIReader.List`, and `state_execution.go` does not filter Pods by `OwnerReferences`.

### 4. Secondary Failure-Path Gaps Exposed by `ActiveDeadlineSeconds`
- **`isJobTerminalTransition` (`internal/provider/processor/predicates.go`)**: Only checks `Succeeded > 0 || Failed > 0`. When Kubernetes fails a Job via `ActiveDeadlineSeconds` while its Pod never started, `JobFailed=True (Reason: DeadlineExceeded)` can be set with `Status.Failed == 0`, so the watch predicate misses the terminal transition. Conversely, with `BackoffLimit = 3`, `Failed: 0 -> 1` fires prematurely on retry #1 and suppresses the real terminal transition.
- **`relabelStaleFailedJobs` (`internal/provider/processor/plan/state/state_recovery.go`)**: Skips Jobs where `job.Status.Failed == 0`, missing `DeadlineExceeded` Jobs that failed with `Failed == 0`.
- **Status resurrection & job-miss loop hazards**:
  - `getCurrentCycleJobs`, `CountRunningJobsInStage`, and `JobExistsForTarget` do not exclude Jobs with `DeletionTimestamp != nil`.
  - `updateExecutionStatuses` does not guard against regressing an already-terminal execution back to `StateRunning`.
  - `markJobAsStale` runs asynchronously (`go s.markJobAsStale`), creating a window where a newly failed/deleted Job can be re-associated.
  - Deleting a stuck Job without synchronously marking `exec.State = StateFailed` + `exec.FinishedAt = now` triggers `consecutiveJobMisses` after 30s, resetting the target to `StatePending` and re-dispatching in an infinite loop.
  - `handleManualRetry` (`state_recovery.go`) resets `RetryCount` and `LastRetryTime` without clearing `ErrorMessage`, which blocks manual `retry-now` if the previous error message matched `ErrorPermanent`.
  - `recovery.ClassifyError` (`internal/recovery/recovery.go`) checks `"deadline exceeded"` (spaced) but not `"deadlineexceeded"` (Kubernetes CamelCase reason).

## Resolution

Implemented **Defense-in-Depth — `ActiveDeadlineSeconds` + Stuck-Startup Detection + Failure-Path Hardening** (see `docs/superpowers/specs/2026-12-25-runner-job-reliability-design.md`):

1. **Kubernetes-native hard ceiling (`ActiveDeadlineSeconds`)**: Every `HibernatePlan` runner Job sets `spec.activeDeadlineSeconds` (configurable via `--runner-job-active-deadline` / `RUNNER_JOB_ACTIVE_DEADLINE` / Helm `operator.runner.activeDeadline`, default `1h`) and aligns the runner container's `--timeout` flag with a `90s` graceful cancellation margin (`activeDeadline - 90s` when `activeDeadline > 2m`).
2. **Controller-side stuck-startup detection (`PodStartupTimeout`)**: Added a shared uncached Pod diagnostic helper (`internal/provider/jobdiag`) using `APIReader` and strict `OwnerReferences` filtering. During execution polling, non-terminal runner Jobs are inspected on their newest owned Pod (or `Job.Status.StartTime` / `CreationTimestamp` when 0 Pods exist):
   - Within the grace period (configurable via `--runner-pod-startup-timeout` / `RUNNER_POD_STARTUP_TIMEOUT` / Helm `operator.runner.podStartupTimeout`, default `5m`), deterministic Kubernetes waiting/scheduling reasons are surfaced immediately on `exec.Message`.
   - Once exceeded, the execution is marked `StateFailed` with `FinishedAt` set and full Pod diagnostic preserved, metrics are emitted, and the stuck Job is synchronously marked stale (`pod-startup-timeout`) and deleted with `DeletePropagationBackground`.
3. **Failure-path hardening**:
   - Unified `jobdiag.TerminationMessage` across both `HibernatePlan` runner Jobs and `Connector` probe Jobs so failures without `/dev/termination-log` fall back through container waiting/terminated reasons (`OOMKilled`, `ImagePullBackOff`), Pod conditions (`Unschedulable`), and Job `Failed` conditions (`DeadlineExceeded`).
   - Updated `isJobTerminalTransition` predicate to check monotonic `JobComplete=True || JobFailed=True` conditions instead of `Succeeded > 0 || Failed > 0`.
   - Excluded deleting Jobs (`DeletionTimestamp != nil`) from cycle listing, concurrency counts, and dispatch checks; guarded already-terminal executions against status regression; made terminal stale-labeling synchronous; cleared `LogsRef`/`JobRef` on job-miss resets; updated `relabelStaleFailedJobs` to use `APIReader` and check `isJobTerminal`; cleared `ErrorMessage` in `handleManualRetry`; and added `"deadlineexceeded"` to transient error patterns.

## Implementation Details

- `internal/wellknown/common.go`: Added `DefaultJobActiveDeadline` (`1h`), `DefaultPodStartupTimeout` (`5m`), and `RunnerDeadlineGrace` (`90s`).
- `internal/provider/jobdiag/jobdiag.go`: Added shared `ListJobPods`, `InspectStartup`, and `TerminationMessage` helpers with uncached `APIReader` reads and `OwnerReferences` filtering.
- `internal/provider/processor/plan/state/state_execution.go`, `state_config.go`, `utils.go`: Wired `ActiveDeadlineSeconds` and `--timeout` in `createRunnerJob`; integrated startup inspection, timeout fail+delete, synchronous stale marking, terminal-state guard, deleting-job exclusion, and `LogsRef`/`JobRef` cleanup on job-miss reset.
- `internal/provider/processor/plan/state/state_recovery.go`: Updated `relabelStaleFailedJobs` (`APIReader`, `isJobTerminal`, continue-on-error) and `handleManualRetry` (clear `ErrorMessage`).
- `internal/provider/processor/predicates.go`: Switched `isJobTerminalTransition` to condition-based `JobComplete=True || JobFailed=True` detection.
- `internal/provider/connector/reconciler.go`: Replaced cached Pod listing with `jobdiag.TerminationMessage(ctx, r.reader(), job)`.
- `internal/recovery/recovery.go`: Added `"deadlineexceeded"` to `transientPatterns`.
- `internal/provider/setup.go`, `internal/provider/processor/setup.go`, `cmd/controller/app/app.go`, `charts/hibernator/values.yaml`, `charts/hibernator/templates/deployment.yaml`: Wired controller flags, env vars, and Helm values.

## Impact

- Eliminates indefinite `HibernatePlan` hangs caused by `ContainerCreating`, `ImagePullBackOff`, `CreateContainerConfigError`, `Unschedulable`, or quota-blocked runner Jobs.
- Surfaces actionable Kubernetes Pod/Container diagnostics immediately in `HibernatePlan.status.executions[].message`, Web UI, and notifications.
- Enables automatic recovery (`PhaseError` backoff retry) in `Strict` mode, continued progress in `BestEffort`/DAG mode, and prompt drain completion during `preSuspension`.
- Eliminates unintended cluster-wide Pod informer caching in the controller.

## Appendix: Historical Proposed Solutions

### Option A: `Job.spec.activeDeadlineSeconds` Only
Set `ActiveDeadlineSeconds` (e.g., `1h`) on runner Jobs so Kubernetes eventually fails stuck Jobs with `DeadlineExceeded`.
- **Pros**: Minimal code change; Kubernetes-native guarantee across controller restarts.
- **Cons**: Forces a bad trade-off between killing legitimate slow executions (RDS/EKS `awaitCompletion` runs) and waiting up to `1h` to react to `ContainerCreating`/`ImagePullBackOff`; K8s deletes the Pod on `DeadlineExceeded`, erasing the underlying container waiting reason.

### Option B: Controller-Side Pod Startup Inspection Only
Detect Pods stuck in `Pending`/waiting states in `updateExecutionStatuses`, mark the target failed, and delete the Job.
- **Pros**: Fast reaction (e.g., `5m`) with exact Pod/container waiting diagnostics preserved.
- **Cons**: Does not bound a runner container that starts and hangs internally if the controller is down or if the runner process deadlocks outside its context timeout.
