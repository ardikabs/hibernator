# Design Spec: Mid-Hibernation & Suspended-Mid-Hibernation Revert

**Date**: 2026-12-26
**Status**: Proposed
**Related**:
- `docs/superpowers/specs/2026-07-22-revert-operation-design.md` (original Error-phase revert design)
- `docs/proposals/0010-control-intent-priority.md` (RFC-0010 Control Intent Priority Model)

---

## 1. Problem & Motivation

Today, `revert` (`hibernator.ardikabs.com/revert=true` / `kubectl hibernator revert`) is strictly restricted to `PhaseError`. That leaves an operational gap when an operator needs to halt an in-progress hibernation (`PhaseHibernating`) and roll back any targets that have already finished shutting down:

1. **Direct halt + rollback is blocked**: `kubectl hibernator revert`, the REST API, the validating webhook, and `revertGate` all reject `PhaseHibernating`.
2. **Two-step halt-then-rollback is also blocked**: If the operator halts hibernation with `suspend`, the plan drains in-flight Runner Jobs and enters `PhaseSuspended` (`suspended-at-phase: Hibernating`). From there:
   - `revert` is rejected because phase is `Suspended`, not `Error`.
   - `resume` during off-hours continues hibernating the remaining targets; `resume` during on-hours (or under an `awake` exception) transitions directly to `Active` without waking the targets that already shut down.
   - `override --to wakeup` and `restart` are both no-ops once in `Active`.

Operators are forced either to restore partially-hibernated resources manually via cloud/cluster APIs (reading values from `kubectl hibernator restore inspect`), or to let the entire hibernation finish into `PhaseHibernated` before overriding to `wakeup`.

---

## 2. Goals & Eligibility Matrix

Extend `revert` to safely halt and roll back an interrupted hibernation across **three eligible states**, while preserving `revert`'s unambiguous semantic: **"stop shutting down and wake back up any targets with live Restore Data."**

| Current Phase | Eligibility Condition | Behavior |
|---|---|---|
| `Error` *(existing)* | Always (unchanged) | Selective wakeup of targets with live Restore Data; no-op (stays `Error`) if none exist. |
| `Hibernating` *(new)* | `OperationTrigger != TriggerRevert` | Stop dispatching new targets/stages → gracefully drain in-flight shutdown Jobs → persist partial `ShutdownExecution` history → selective wakeup (or clean `Active`/auto-suspend if 0 targets captured live Restore Data). |
| `Suspended` *(new)* | `hibernator.ardikabs.com/suspended-at-phase == Hibernating` (and for Web UI/API: not `spec.suspend: true`) | Verify/drain any lingering Jobs → clear suspension markers → selective wakeup (or clean `Active`/auto-suspend if 0 targets captured live Restore Data). |
| `Active`, `Hibernated`, `WakingUp`, other `Suspended` | **Not eligible** | Rejected by CLI, API, webhook, and `revertGate`. |

---

## 3. State Machine Design

### 3.1 Priority & Gate Routing (`gates.go`, `state_selection.go`)

RFC-0010 gate priority remains unchanged:
1. `deletionGate` (Tier 1)
2. `suspensionGate` (Tier 2) — note: already returns `nil` when `Phase == PhaseSuspended`
3. `revertGate` (Tier 3)
4. Phase-based dispatch (`hibernatingState`, `wakingUpState`, `suspendedState`, `recoveryState`, `selectIdleHandler`)

Update `revertGate` to match when `AnnotationRevert == "true"`, `OperationTrigger != TriggerRevert`, and any of:
- `plan.Status.Phase == PhaseError`
- `plan.Status.Phase == PhaseHibernating`
- `plan.Status.Phase == PhaseSuspended && plan.Annotations[AnnotationSuspendedAtPhase] == string(PhaseHibernating)`

**Interaction with `suspensionGate`:**
- **Suspend applied during a mid-`Hibernating` revert drain**: `suspensionGate` runs before `revertGate`, so `preSuspensionState` wins, drains remaining Jobs, clears `AnnotationRevert`, and enters `PhaseSuspended` (`suspended-at-phase: Hibernating`). The operator can still run `revert` again later from `PhaseSuspended`.
- **Revert applied in `PhaseSuspended`**: `suspensionGate` bypasses when already `PhaseSuspended`, allowing `revertGate` to invoke `revertState`. `revertState` **must clear the suspension markers before transitioning out of `PhaseSuspended`** (Section 3.3), otherwise `suspensionGate` would immediately re-intercept on the next tick when the phase becomes `WakingUp` or `Active`.

### 3.2 Graceful Execution Drain & Timeout (`state_revert.go`)

When `revertState.Handle` runs for `PhaseHibernating` (or defensively for `PhaseSuspended` with `suspended-at-phase: Hibernating`, in case `preSuspensionState.OnDeadline` forced suspension while a Job was still running):

1. Verify `AnnotationRevert == "true"` via `s.APIReader` (existing stale-informer guard).
2. Call `s.awaitExecutionDrain(ctx)` (reusing the exact helper in `state.go`):
   - Polls current-cycle Jobs and updates `Status.Executions`.
   - Because `revertGate` intercepts before `hibernatingState`, **no pending targets or subsequent stages are dispatched**.
   - While any target has `LogsRef != "" && FinishedAt == nil`, returns `StateResult{RequeueAfter: RequeueIntervalOnExecution, TimeoutAfter: TimeoutExecutionDrain}` (30m, matching `TimeoutTransitionToSuspended`).
3. **Drain timeout (`revertState.OnDeadline`)**:
   - Unlike `preSuspensionState.OnDeadline` (which forces `PhaseSuspended`), `revertState` **must not** force `PhaseWakingUp` while a shutdown Job is still alive — doing so risks concurrent shutdown and wakeup Jobs on the same target (cloud API and Restore ConfigMap races).
   - Instead, `OnDeadline`:
     1. Persists partial `ShutdownExecution` history if `hasExecutionProgress(plan)`.
     2. Removes `AnnotationRevert` (preventing automatic re-trigger loops).
     3. Transitions the plan to `PhaseError` with a clear `ErrorMessage` (e.g. `"revert drain timeout: in-flight shutdown jobs did not finish within 30m; inspect runner jobs and retry revert"`).

### 3.3 Clearing Suspension Markers on `PhaseSuspended` Revert

Before transitioning out of `PhaseSuspended` (whether to `WakingUp` or `Active`), `revertState` atomically patches the plan (`patchAndPreserveStatus`):
- Clear `spec.suspend = false` **only if** `plan.Spec.Suspend == true` (leaving `spec` untouched on annotation-only suspensions so GitOps tools see zero drift).
- Delete `AnnotationSuspendUntil`, `AnnotationSuspendReason`, and `AnnotationSuspendedAtPhase`.
- Preserve `AnnotationRevert: "true"` so `idleState` consumes it upon completion and applies the standard post-revert schedule behavior.

### 3.4 Partial History & Zero-Live-Data Handling

Once drained:

1. **Partial `ShutdownExecution` history** (for `PhaseHibernating` and `PhaseSuspended`):
   - If `hasExecutionProgress(plan)`, record `ShutdownExecution = BuildOperationSummary(...)` into `Status.ExecutionHistory` for `CurrentCycleID` before overwriting `Status.Executions` for wakeup (matching `hibernatingState.OnError`).
2. **Target list & live Restore Data check**:
   - Resolve `targetList` from `PlanSnapshot` (if matching `CurrentCycleID`) or `plan.Spec.Targets` (existing logic).
   - Check `RestoreManager.Load` for at least one target with `data != nil && data.IsLive`.
3. **Branch on live Restore Data**:
   - **Live Restore Data exists** → Transition to `PhaseWakingUp` (`CurrentStageIndex: 0`, `CurrentOperation: OperationWakeUp`, `OperationTrigger: TriggerRevert`, `Executions: buildExecutionsWithSeededSkips(...)`, `ErrorMessage: ""`). Leave `AnnotationRevert: "true"` for `idleState` to consume after wakeup completes.
   - **No live Restore Data exists**:
     - If source phase was **`PhaseError`** *(unchanged)*: remove `AnnotationRevert`, set `ErrorMessage = "revert skipped: no targets have live restore data"`, stay in `PhaseError`.
     - If source phase was **`PhaseHibernating` or `PhaseSuspended`**: nothing actually shut down, so rollback is already complete! Transition directly to **`PhaseActive`** (`OperationTrigger: TriggerRevert`, `ErrorMessage: ""`), keeping `AnnotationRevert: "true"`, and return `StateResult{Requeue: true}`. On the immediate requeue, `idleState` consumes `AnnotationRevert`:
       - During **off-hours** → automatically sets `suspend-until` to the end of the hibernation window (`suspend-reason: revert`, fallback `spec.suspend: true`) so the schedule doesn't immediately re-hibernate.
       - During **on-hours** → removes `AnnotationRevert` and stays `Active`.

### 3.5 State Transition Diagram

```
Hibernating ──(revert=true)──► revertState (drain running Jobs)
                                 ├──(drain timeout 30m)──► Error (revert cleared)
                                 ├──(drained, no live data)──► Active ──► idleState consumes revert
                                 │                                         ├──(on-hours)──► Active
                                 │                                         └──(off-hours)─► Suspended (until wakeup)
                                 └──(drained, live data)──► WakingUp ──► Active ──► idleState consumes revert
                                                                                     ├──(on-hours)──► Active
                                                                                     └──(off-hours)─► Suspended (until wakeup)

Suspended (at Hibernating) ──(revert=true)──► revertState (verify drained + clear suspension)
                                                └──► same branches as above
```

---

## 4. Webhook, API, CLI, and Web UI Changes

### 4.1 Admission Webhook (`internal/validationwebhook/hibernateplan_validator.go`)
- Allow adding `AnnotationRevert=true` when `newPlan.Status.Phase` is:
  - `PhaseError`
  - `PhaseHibernating`
  - `PhaseSuspended` **and** `newPlan.Annotations[AnnotationSuspendedAtPhase] == string(PhaseHibernating)`
- Mutual exclusivity with `override-action=true` and `restart=true` remains unchanged.

### 4.2 REST API & OpenAPI (`api/openapi/v1/openapi.yaml`, `internal/api/server/plan_actions.go`)
- Add optional `suspendedAtPhase?: PlanPhase` to `PlanControls` schema (`toV1PlanControls` populates it from `AnnotationSuspendedAtPhase` when present), so both the Status Board and Plan Detail page can determine revert eligibility without inspecting raw annotations.
- Update `PlanActionRevert` in `planActionPatch`:
  - Reject with `suspendedInSpec` (`409`) if `plan.Spec.Suspend == true` (matching `PlanActionResume` — the API never mutates `spec`).
  - Allow when:
    - `Phase == PhaseError`, OR
    - `Phase == PhaseHibernating`, OR
    - `Phase == PhaseSuspended && Annotations[AnnotationSuspendedAtPhase] == string(PhaseHibernating)` (annotation-only suspension).
  - Return a phase-aware confirmation message (e.g., for `PhaseHibernating`: notes that running targets will finish draining before completed targets are woken up).
- Regenerate `internal/api/v1/gen.go` (`make generate-openapi`) and `ui/src/lib/api/schema.d.ts` (`npm run generate:api` in `ui/`).

### 4.3 CLI (`cmd/kubectl-hibernator/cli/revert/command.go`)
- Allow `PhaseError`, `PhaseHibernating`, and `PhaseSuspended` (when `suspended-at-phase == Hibernating`).
- If `PhaseSuspended` and `suspended-at-phase != Hibernating`, return a clear error explaining why revert isn't eligible (e.g., suspended at `Active`/`Hibernated`/`WakingUp`).
- Update `--dry-run` preview:
  - In `PhaseHibernating`, display per-target execution state (`Completed` / `Running (will drain)` / `Pending (will not start)`) alongside live Restore Data status.
  - In `PhaseSuspended`, note that suspension will be cleared before selective wakeup runs.
- Update `--wait` loop:
  - Handle intermediate `PhaseHibernating` (draining) and `PhaseWakingUp` states cleanly before reaching terminal `PhaseActive` / `PhaseSuspended` (with `suspend-reason: revert` and `revert` annotation cleared) / `PhaseError`.
  - Note: when starting from `PhaseSuspended`, do **not** treat the initial `PhaseSuspended` (while `AnnotationRevert == "true"`) as already completed — wait until `AnnotationRevert` is removed and the plan reaches its post-revert terminal phase!

### 4.4 Web UI (`ui/src/lib/views/plan-actions.ts`, `ui/src/components/plan-actions-menu.tsx`)
- In `availablePlanActions`:
  - Show **Revert** when `!pending` and:
    - `phase === "Error"` *(existing)*
    - `phase === "Hibernating"` — description: `"Stop remaining hibernation stages, let running targets finish draining, and wake up targets that already hibernated."`
    - `phase === "Suspended" && controls.suspendedAtPhase === "Hibernating"` *(note: `controls.suspendedInSpec` already returns `[]` earlier)* — description: `"Clear this suspension and wake up targets that hibernated before the plan was suspended."`
- Update `describePlanActionResult` for phase-aware feedback.

---

## 5. Explicit Constraint: Why Mid-`WakingUp` Revert Is Not Supported

Mid-execution `revert` is intentionally **limited to `PhaseHibernating` (and `PhaseSuspended` at `Hibernating`)** and **does not cover `PhaseWakingUp`**.

### Technical Constraints

1. **Restore Data Integrity & Partial-Wakeup Semantics (`internal/restore/manager.go`, `cmd/runner/app/runner.go`)**:
   - During `WakingUp`, each completed target runs `MarkTargetRestored`, setting `restored-{target}: "true"` on the ConfigMap and flipping its Restore Data `IsLive = false`, while still-hibernated targets retain `IsLive = true` with their original pre-hibernation state.
   - Rolling back mid-`WakingUp` would require selectively re-hibernating **only** the targets that already woke up while seeding still-hibernated targets as `StateSkipped` (otherwise re-running shutdown on an already-hibernated target risks mutating/overwriting its original Restore Data).
   - Under an `awake` partial override (`HIBERNATOR_PARTIAL_WAKEUP=true`), `MarkTargetRestored` is intentionally skipped, so `IsLive` remains `true` even after wakeup—meaning Restore Data alone cannot distinguish woken vs. still-hibernated targets.
   - Re-hibernating a target that already set `restored-{target}: "true"` would also require selectively clearing that annotation without unlocking the `CycleID` of still-hibernated targets.
2. **Bidirectional State Machine & Ping-Pong Complexity**:
   - Existing `revert` is unidirectional (`→ WakingUp → Active / Suspended`). Supporting `WakingUp → Hibernating → Hibernated / Suspended` would require mirroring revert consumption in `idleState`'s `PhaseHibernated` branch (auto-suspending during on-hours), clearing `AnnotationRevert` in `hibernatingState.OnError`, and guarding `revertGate` against ping-ponging when `AnnotationRevert=true` remains present across the transition.
3. **`CycleID` & `ExecutionHistory` Collisions**:
   - Each `ExecutionHistory` entry holds a single `ShutdownExecution` and `WakeupExecution` per `CycleID`. Re-hibernating mid-wakeup within the same `CycleID` collides with the original `ShutdownExecution`, whereas minting a new `CycleID` breaks `PlanSnapshot` cycle locking and mismatches still-hibernated targets' `CycleID`.
4. **Cloud Provider Transitional State Failures**:
   - Unlike halting a shutdown, issuing `Shutdown` immediately after a `WakeUp` Runner Job exits frequently hits cloud-provider transitional states (e.g., RDS `starting` / `configuring-enhanced-monitoring`, EKS node groups still joining, Karpenter provisioning) where stop/scale-down APIs fail—pushing the plan into `PhaseError` anyway.

### Guidance for Users Who Need to Halt a `WakingUp` in Progress

Document this recommended workflow in user guides (`website/docs/user-guides/override-actions.md` and `website/docs/user-guides/plan-suspension.md`):

- **Option A — Let `WakingUp` complete, then force hibernation back on (safest & cleanest):**
  Wait for the plan to reach `PhaseActive` (so Restore Data unlocks cleanly and cloud resources finish booting into a stable state), then force hibernation:
  ```bash
  kubectl hibernator override <plan> --to hibernate --until "<deadline>"
  ```
- **Option B — Halt remaining wakeup stages immediately (if you cannot wait for remaining stages to boot):**
  Suspend the plan to stop pending targets/stages from starting (in-flight wakeup Jobs drain gracefully):
  ```bash
  kubectl hibernator suspend <plan> --until "<deadline>" --reason "halt wakeup"
  ```
  Note that targets whose wakeup Job had already completed will remain up while suspended. Once you are ready to bring the plan back under control:
  - Resuming during **off-hours** transitions to `Hibernated` (does **not** automatically re-shut-down the targets that already woke—you can then run `kubectl hibernator restart <plan>` or `override --to hibernate` once settled, or stop those specific resources manually).
  - Resuming during **on-hours** continues waking the remaining targets cleanly, after which `override --to hibernate` can shut everything down cleanly with fresh Restore Data.

---

## 6. Documentation Updates

- `website/docs/user-guides/override-actions.md`: Document `revert` eligibility (`Error`, `Hibernating`, `Suspended` at `Hibernating`), drain behavior, zero-live-data behavior, and a dedicated callout explaining why mid-`WakingUp` revert is not supported + the user workaround above.
- `website/docs/user-guides/plan-suspension.md`: Cross-link reverting from `Suspended` when halted mid-hibernation, and note the mid-`WakingUp` halt workaround.
- `website/docs/user-guides/web-ui.md`, `website/docs/reference/rest-api.md`, `website/docs/concepts/hibernateplan.md`, `docs/proposals/0010-control-intent-priority.md`: Update Revert phase tables and descriptions.
- `website/docs/user-guides/cli.md`: Regenerate CLI docs after updating `kubectl hibernator revert` command help text.
- `docs/user-journey/`: Add/update user journey documentation covering halting an in-progress hibernation (direct revert and suspend-then-revert) and the mid-`WakingUp` guidance.

---

## 7. Verification Plan

- **Controller & State Machine unit tests**:
  - `internal/provider/processor/plan/state/state_test.go` (`revertGate` for `PhaseHibernating`, `PhaseSuspended` with `suspended-at-phase: Hibernating` vs other phases, `OperationTrigger == TriggerRevert` skip, `suspensionGate` precedence).
  - `internal/provider/processor/plan/state/state_revert_test.go` (draining active Jobs, drain timeout `OnDeadline` → `PhaseError`, zero live Restore Data from `Hibernating`/`Suspended` → `PhaseActive` keeping `AnnotationRevert`, clearing `spec.suspend` + suspension annotations from `PhaseSuspended`, GitOps annotation-only preservation, partial `ShutdownExecution` history persisted).
- **Admission Webhook unit tests**: `internal/validationwebhook/hibernateplan_validator_test.go` (allow `revert` in `Hibernating` and `Suspended` at `Hibernating`; reject in `Active`, `Hibernated`, `WakingUp`, and `Suspended` at `Active`/`Hibernated`/`WakingUp`/`Error`).
- **REST API unit tests**: `internal/api/server/plan_actions_test.go` (`PlanActionRevert` in `Error`, `Hibernating`, annotation-only `Suspended` at `Hibernating`; `409 suspended_in_spec` when `spec.suspend: true`; `409 action_not_applicable` in `WakingUp` / other `Suspended`; `toV1PlanControls` sets `SuspendedAtPhase`).
- **CLI unit tests**: `cmd/kubectl-hibernator/cli/revert/command_test.go` (eligible phases, `--dry-run` output for `Hibernating`/`Suspended`, `--wait` starting from `Suspended` does not exit prematurely before revert completes).
- **Web UI unit tests**: `ui/src/lib/views/__tests__/plan-actions.test.ts` (Revert offered for `Error`, `Hibernating`, and annotation-only `Suspended` with `suspendedAtPhase === "Hibernating"`; hidden for `WakingUp`, `suspendedInSpec`, and other `Suspended` phases).
- **E2E tests** (`test/e2e/...`): Plan test additions for later explicit execution only when requested by the user.
