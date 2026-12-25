# Design Spec: Runner Job Reliability — `ActiveDeadlineSeconds` & Stuck-Startup Detection

**Date**: 2026-12-25
**Related Finding**: `docs/findings/2026-12-25-runner-job-stuck-non-terminal.md`
**Status**: Proposed

---

## 1. Goal

Ensure `HibernatePlan` runner Jobs (and Connector probe Jobs) never hang indefinitely when a Job's Pod fails to start or gets stuck in non-terminal states (`ContainerCreating`, `ImagePullBackOff`, `ErrImagePull`, `CreateContainerConfigError`, `InvalidImageName`, `Pending`/`Unschedulable`, or 0-Pod quota blocks), while surfacing exact Kubernetes diagnostics and allowing the controller's recovery/state machine to react cleanly.

---

## 2. Design Overview

### 2.1 Configuration & Defaults (Controller-Level, No CRD Change)

Add two controller-level timeouts with safe defaults, wired through CLI flags, environment variables, Helm `values.yaml`, `ProviderOptions`, `processor.Options`, and `state.ExecutorInfra`:

| Setting | Flag | Env Var | Helm Value | Default |
|---|---|---|---|---|
| Runner Job hard deadline | `--runner-job-active-deadline` | `RUNNER_JOB_ACTIVE_DEADLINE` | `operator.runner.activeDeadline` | `1h` (`3600s`) |
| Runner Pod startup timeout | `--runner-pod-startup-timeout` | `RUNNER_POD_STARTUP_TIMEOUT` | `operator.runner.podStartupTimeout` | `5m` (`300s`) |

- Zero-value safety: if `ExecutorInfra.JobActiveDeadline <= 0`, fall back to `wellknown.DefaultJobActiveDeadline` (`1h`). If `ExecutorInfra.PodStartupTimeout <= 0`, fall back to `wellknown.DefaultPodStartupTimeout` (`5m`).
- `createRunnerJob`:
  - Sets `Job.Spec.ActiveDeadlineSeconds = ptr.To(int64(activeDeadline.Seconds()))`.
  - Passes `"--timeout", runnerTimeout.String()` to runner container `Args` (aligned with `activeDeadline` minus a small grace or equal to `activeDeadline`, so the runner attempts graceful cancellation before K8s forcefully kills the Pod). Specifically: if `activeDeadline > 2m`, pass `activeDeadline - 90s` as `--timeout` (or `activeDeadline` if smaller), mirroring `connector/job.go`'s `90s` grace pattern!

### 2.2 Shared Uncached Pod Inspection & Failure Diagnostics (`pkg/k8sutil/jobpod.go` or `internal/provider/jobdiag`)

Create a small, focused helper package (e.g. `internal/provider/jobdiag`) used by **both** `HibernatePlan` runner Jobs and `Connector` probe Jobs:

1. **Uncached, Owner-Filtered Pod Listing (`ListJobPods`)**:
   - Uses `APIReader` (`client.Reader`, falling back to `Client` only if `APIReader == nil` in tests) with `client.InNamespace(job.Namespace)` and `client.MatchingLabels(job.Spec.Template.Labels)`.
   - Filters strictly by `OwnerReferences`: `ref.Kind == "Job" && ref.Name == job.Name` (and `ref.UID == job.UID` when both are non-empty).
   - Sorts newest-first by `CreationTimestamp`.

2. **Startup / Stuck-Pod Inspection (`InspectStartup`)**:
   - Examines the **newest** owned Pod (never an older `Failed` Pod from a prior `BackoffLimit` retry!).
   - **Case A — 0 Pods exist** (`len(pods) == 0`):
     - Startup anchor time: `job.Status.StartTime` (else `job.CreationTimestamp`).
     - Still starting; diagnostic reason = `"PodCreationPending"`, detail = `"waiting for Kubernetes Job controller to create runner pod"`.
   - **Case B — Newest Pod already started or terminated** (`pod.Status.Phase == Running`, `Succeeded`, or `Failed`, OR any container in `ContainerStatuses` has `State.Running != nil` or `State.Terminated != nil` and all init containers completed):
     - Not stuck in startup (`Started = true`).
   - **Case C — Newest Pod is `Pending` / container not yet started**:
     - Startup anchor time: `pod.CreationTimestamp.Time` (fallback `job.Status.StartTime`/`CreationTimestamp`).
     - Extract the most specific waiting/scheduling diagnostic in priority order:
       1. `InitContainerStatuses`: any container with `State.Waiting != nil` (e.g., `ImagePullBackOff`, `ErrImagePull`, `CreateContainerConfigError`, `CrashLoopBackOff`, `PodInitializing`).
       2. `ContainerStatuses`: any container with `State.Waiting != nil` (e.g., `ContainerCreating`, `ImagePullBackOff`, `ErrImagePull`, `CreateContainerConfigError`, `InvalidImageName`, `CreateContainerError`, `RunContainerError`).
       3. `Pod.Status.Conditions`: `PodScheduled == False` (e.g., `Unschedulable: 0/3 nodes are available...`).
       4. `Pod.Status.Reason` / `Pod.Status.Message`.
       5. Default fallback: `Reason = "Pending"`, `Message = "waiting for runner pod to start"`.
     - Produce a **deterministic** message string (no ticking seconds/timestamps!) so `executionStatesEqual` only writes status when the reason/message actually changes.

3. **Terminal Failure Message Extraction (`TerminationMessage`)**:
   - Priority order for a failed Job:
     1. `ContainerStatuses[*].State.Terminated.Message` or `LastTerminationState.Terminated.Message` (preserves existing `/dev/termination-log` behavior).
     2. `InitContainerStatuses[*]` / `ContainerStatuses[*]` waiting reason+message or `Terminated.Reason` (e.g., `OOMKilled`, exit code).
     3. `Pod.Status.Conditions` (`PodScheduled=False`) or `Pod.Status.Reason`/`Message`.
     4. Job `Failed` condition `Reason: Message` (e.g., `DeadlineExceeded: Job was active longer than specified deadline`).
   - Used by both `state_execution.go` (`getTerminationMessageFromPod`) and `connector/reconciler.go` (`terminationMessage` / `consume`).

### 2.3 `updateExecutionStatuses` Flow & Safety Guards (`state_execution.go`)

1. **Skip already-terminal executions** (`StateCompleted`, `StateFailed`, `StateAborted`, `StateSkipped`) in `updateExecutionStatuses` so a lingering or deleting Job can never regress a terminal execution back to `StateRunning`.
2. **Exclude deleting Jobs** (`job.DeletionTimestamp != nil`) in `getCurrentCycleJobs`, `CountRunningJobsInStage`, and `JobExistsForTarget`.
3. **When a matching non-stale, non-terminal Job is found**:
   - Inspect startup state via `jobdiag.InspectStartup(ctx, reader, &job)`.
   - If the container has **started** (`Started == true`) and `job.Status.Active > 0`:
     - Set `exec.State = StateRunning` and `exec.Message = "A <op> operation is already in progress"` (existing behavior).
   - If the container has **not started** (`Started == false`):
     - Compute `elapsed := s.Clock.Since(startup.Since)`.
     - If `elapsed >= podStartupTimeout`:
       - Mark `exec.State = StateFailed`.
       - Set `exec.FinishedAt = ptr.To(metav1.NewTime(s.Clock.Now()))` (ensures `awaitExecutionDrain` unblocks immediately).
       - Set `exec.Message = fmt.Sprintf("pod startup timeout (%s): %s", podStartupTimeout, startup.Diagnostic())`.
       - Emit `ExecutionTotal` / `ExecutionDuration` metrics (status = `"failed"`).
       - **Synchronously** mark the Job stale (`LabelStaleRunnerJob = "true"`, `LabelStaleReasonRunnerJob = "pod-startup-timeout"`) and delete the Job (`client.PropagationPolicy(metav1.DeletePropagationBackground)`) so the stuck Pod stops consuming resources and cannot be re-associated or trigger `consecutiveJobMisses`.
     - Else (within startup grace):
       - Keep/set `exec.State = StateRunning` (if `job.Status.Active > 0` or `exec.State == StateRunning`) or leave `StatePending` if 0 Pods yet, and set `exec.Message = fmt.Sprintf("Waiting for pod startup (%s)", startup.Diagnostic())` so operators immediately see why startup is delayed.
4. **When `JobFailed == True`**:
   - Use `jobdiag.TerminationMessage(ctx, reader, &job)` (which always returns a meaningful diagnostic, falling back to `cond.Reason: cond.Message` if `/dev/termination-log` is empty).
   - Mark the Job stale synchronously (or keep non-blocking? Note: synchronous patch is a single fast API call and eliminates the status-resurrection race; since we also guard terminal `exec.State`, synchronous patch on terminal transition is clean and deterministic).
5. **Job-miss reset cleanup**:
   - When `OnJobMissing` reaches threshold and resets `exec.State = StatePending`, also clear `exec.LogsRef = ""` and `exec.JobRef = ""` so `awaitExecutionDrain` (`exec.LogsRef != "" && exec.FinishedAt == nil`) doesn't stay stuck for 30m after manual Job deletion.

### 2.4 Predicate & Recovery Fixes

1. **`internal/provider/processor/predicates.go`**:
   - Update `isJobTerminalTransition` to check `JobComplete == True || JobFailed == True` conditions (matching `state/utils.go:isJobTerminal` and `connector/reconciler.go:jobFinished`).
   - Update `predicates_test.go` accordingly and add explicit tests for `DeadlineExceeded` (`JobFailed=True, Failed=0`) and intermediate backoff failure (`Failed: 0 -> 1` with no `JobFailed` condition → must NOT fire early).
2. **`internal/provider/processor/plan/state/state_recovery.go`**:
   - In `relabelStaleFailedJobs`: read via `APIReader` (fallback `Client`), treat any Job with `job.Status.Failed > 0 || isJobTerminal(&job)` as stale-eligible (catches `DeadlineExceeded` with `Failed == 0`), and `continue` rather than returning early on a single patch error.
   - In `handleManualRetry`: clear `p.Status.ErrorMessage = ""` alongside `RetryCount = 0` and `LastRetryTime = nil` so manual `retry-now` always works even after an `ErrorPermanent`-classified failure.
3. **`internal/recovery/recovery.go`**:
   - Add `"deadlineexceeded"` to `transientPatterns` alongside `"deadline exceeded"`.

---

## 3. Verification Plan

- Unit tests for `internal/provider/jobdiag` (0-Pod, `ContainerCreating`, `ImagePullBackOff`, `InitContainer` waiting, `PodScheduled=False`/`Unschedulable`, multi-Pod backoff where Pod #1 failed and Pod #2 is fresh, `Terminated.Message` priority, `DeadlineExceeded` fallback, `OwnerReferences` filtering).
- Unit tests in `internal/provider/processor/plan/state/state_execution_test.go` covering:
  - `createRunnerJob` sets `ActiveDeadlineSeconds` and `--timeout`.
  - Stuck `ContainerCreating` / `ImagePullBackOff` / 0-Pod surfaces deterministic waiting message during grace, then fails target with `FinishedAt`, stales + deletes Job after `PodStartupTimeout`.
  - Multi-Pod backoff retry measures startup grace from Pod #2 `CreationTimestamp`, not Job `StartTime`.
  - `JobFailed=True (DeadlineExceeded)` with empty termination log captures condition message.
  - Already-terminal execution does not regress to `StateRunning`.
  - `preSuspension` drain unblocks immediately when stuck Job hits startup timeout.
- Unit tests in `internal/provider/processor/predicates_test.go`, `internal/provider/processor/plan/state/state_recovery_test.go`, `internal/provider/connector/reconciler_test.go`, `internal/recovery/recovery_test.go`, and `cmd/controller/app/app_test.go`.
- Helm template check (`helm template`) verifying `RUNNER_JOB_ACTIVE_DEADLINE` and `RUNNER_POD_STARTUP_TIMEOUT` render cleanly in `deployment.yaml`.
