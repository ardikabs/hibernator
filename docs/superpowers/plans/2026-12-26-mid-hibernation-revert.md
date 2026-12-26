# Mid-Hibernation & Suspended-Mid-Hibernation Revert — Implementation Plan

- **Spec:** `docs/superpowers/specs/2026-12-26-mid-hibernation-revert-design.md`
- **Date:** 2026-12-26

---

## Tasks

### 1. Gate routing & drain timeout constant (`internal/provider/processor/plan/state/`, `internal/wellknown/`)
- In `internal/provider/processor/plan/state/gates.go`:
  - Add helper `isRevertEligible(plan *hibernatorv1alpha1.HibernatePlan) bool` returning `true` for:
    - `PhaseError`
    - `PhaseHibernating`
    - `PhaseSuspended` when `plan.Annotations[wellknown.AnnotationSuspendedAtPhase] == string(hibernatorv1alpha1.PhaseHibernating)`
  - Update `revertGate` to use `isRevertEligible(plan)` while preserving the `OperationTrigger == TriggerRevert` loop guard and `AnnotationRevert == "true"` check.
  - Update comments in `gates.go` and `state_selection.go`.
- In `internal/wellknown/intervals.go`:
  - Confirm `TimeoutTransitionToSuspended` (30m) or add a named alias/constant `TimeoutRevertDrain = 30 * time.Minute` for clarity in `revertState`.
- Update gate unit tests in `internal/provider/processor/plan/state/state_test.go`.

### 2. Extend `revertState` for draining, suspension cleanup, partial history, and zero-live-data (`internal/provider/processor/plan/state/state_revert.go`)
- In `revertState.Handle(ctx)`:
  - Keep the existing `APIReader` live-check guard for `AnnotationRevert == "true"`.
  - When `plan.Status.Phase == PhaseHibernating` or `plan.Status.Phase == PhaseSuspended`:
    - Call `s.awaitExecutionDrain(ctx)`. If `!drained`, return `result, nil` (no new jobs/stages are dispatched; running jobs drain gracefully).
  - If `plan.Status.Phase == PhaseSuspended`:
    - Clear suspension markers via a single `patchAndPreserveStatus` merge patch before transitioning:
      - Clear `plan.Spec.Suspend = false` only if `plan.Spec.Suspend` was `true` (leave `spec` untouched for annotation-only / GitOps plans).
      - Delete `AnnotationSuspendUntil`, `AnnotationSuspendReason`, and `AnnotationSuspendedAtPhase`.
      - Keep `AnnotationRevert: "true"`.
  - If `plan.Status.Phase == PhaseHibernating || plan.Status.Phase == PhaseSuspended` and `hasExecutionProgress(plan)`:
    - Persist partial `ShutdownExecution = BuildOperationSummary(s.Clock, plan, hibernatorv1alpha1.OperationHibernate)` into `Status.ExecutionHistory` for `CurrentCycleID` (matching `hibernatingState.OnError`).
  - When `!hasLiveRestoreData`:
    - If `plan.Status.Phase == PhaseError`: keep existing behavior (remove `AnnotationRevert`, set `ErrorMessage`, stay in `PhaseError`).
    - If `plan.Status.Phase == PhaseHibernating || plan.Status.Phase == PhaseSuspended`: transition directly to `PhaseActive` (`OperationTrigger: TriggerRevert`, `ErrorMessage: ""`), keeping `AnnotationRevert: "true"` and returning `StateResult{Requeue: true}` so `idleState` consumes it (auto-suspending until end of off-hours window if off-hours, or staying `Active` if on-hours).
  - When `hasLiveRestoreData`:
    - Transition to `PhaseWakingUp` (`CurrentStageIndex: 0`, `CurrentOperation: OperationWakeUp`, `OperationTrigger: TriggerRevert`, `ErrorMessage: ""`, `Executions: buildExecutionsWithSeededSkips(...)`) with existing `EventStart` + phase-change hooks.
- Add `revertState.OnDeadline(ctx)`:
  - Persist partial `ShutdownExecution` if `hasExecutionProgress(plan)`.
  - Remove `AnnotationRevert` via `patchAndPreserveStatus`.
  - Transition to `PhaseError` with a clear drain-timeout `ErrorMessage` (do **not** force `PhaseWakingUp` while shutdown Jobs may still be running).
- Add comprehensive unit tests in `internal/provider/processor/plan/state/state_revert_test.go` (drain deferral, drain completion, `OnDeadline` timeout → `PhaseError`, zero live data from `Hibernating`/`Suspended` → `Active` + `idleState` auto-suspend, clearing `spec.suspend` vs annotation-only preservation, partial `ShutdownExecution` history, `suspensionGate` precedence over mid-`Hibernating` revert).

### 3. Admission webhook validation (`internal/validationwebhook/`)
- Update `HibernatePlanValidator.ValidateUpdate` in `internal/validationwebhook/hibernateplan_validator.go`:
  - Allow adding `AnnotationRevert=true` when `newPlan.Status.Phase` is `PhaseError`, `PhaseHibernating`, or `PhaseSuspended` with `newPlan.Annotations[AnnotationSuspendedAtPhase] == string(PhaseHibernating)`.
  - Produce a descriptive forbidden message listing the eligible phases (and explicitly noting why `WakingUp` / other `Suspended` phases are ineligible).
- Update and add test cases in `internal/validationwebhook/hibernateplan_validator_test.go`.

### 4. OpenAPI contract & REST API (`api/openapi/v1/`, `internal/api/`)
- In `api/openapi/v1/openapi.yaml`:
  - Add optional `suspendedAtPhase` (`$ref: "#/components/schemas/PlanPhase"`) to `PlanControls`.
  - Update `RunPlanAction` documentation table for `revert` preconditions (`Error`, `Hibernating`, or annotation-only `Suspended` at `Hibernating`).
- Run `make generate-openapi` to regenerate `internal/api/v1/gen.go`.
- In `internal/api/server/plan_actions.go`:
  - Populate `c.SuspendedAtPhase` in `toV1PlanControls` when `AnnotationSuspendedAtPhase` is non-empty.
  - Update `case v1.PlanActionRevert:` in `planActionPatch`:
    - Return `suspendedInSpec` (`409`) if `plan.Spec.Suspend` is `true`.
    - Allow `PhaseError`, `PhaseHibernating`, and `PhaseSuspended` with `AnnotationSuspendedAtPhase == string(PhaseHibernating)`.
    - Return phase-appropriate confirmation message (noting graceful drain when `PhaseHibernating`).
- Add unit tests in `internal/api/server/plan_actions_test.go`.

### 5. CLI `kubectl hibernator revert` (`cmd/kubectl-hibernator/cli/revert/`)
- Update `cmd/kubectl-hibernator/cli/revert/command.go`:
  - Allow `PhaseError`, `PhaseHibernating`, and `PhaseSuspended` (only when `suspended-at-phase == Hibernating`).
  - Update `revertPhaseError` message to clearly explain eligible phases and guide users on what to do for `WakingUp` (let finish + `override --to hibernate`, or `suspend` to halt remaining stages).
  - Update `runDryRun` to show current execution states (`Completed`, `Running (will drain)`, `Pending (will skip)`) when called in `PhaseHibernating`, and note suspension clearance when called in `PhaseSuspended`.
  - Fix `waitForRevert` so starting from `PhaseSuspended` does not exit immediately while `AnnotationRevert == "true"` is still pending; wait until `AnnotationRevert` is cleared and phase settles into `Active`, `Suspended` (post-revert), or `Error`.
  - Update command `Short`/`Long`/`Example` help text (including the note on `WakingUp` not being covered).
- Update tests in `cmd/kubectl-hibernator/cli/revert/command_test.go`.

### 6. Web UI (`ui/`)
- Run `npm run generate:api` in `ui/` so `ui/src/lib/api/schema.d.ts` picks up `PlanControls.suspendedAtPhase`.
- In `ui/src/lib/views/plan-actions.ts`:
  - Update `availablePlanActions` to offer `revert` when `!pending` and:
    - `phase === "Error"`, OR
    - `phase === "Hibernating"`, OR
    - `phase === "Suspended" && controls.suspendedAtPhase === "Hibernating"` (with `controls.suspendedInSpec` still returning `[]`).
  - Tailor `description` per phase (mentioning graceful drain in `Hibernating` and clearing suspension in `Suspended`).
  - Update `describePlanActionResult` if needed for phase-appropriate messaging.
- Update `ui/src/lib/views/__tests__/plan-actions.test.ts`.

### 7. Documentation & User Journey
- Update `website/docs/user-guides/override-actions.md`:
  - Document `revert` support for `Error`, `Hibernating`, and `Suspended` (suspended at `Hibernating`).
  - Add a dedicated section/callout explaining **why mid-`WakingUp` revert is not supported** and the **recommended user workarounds** (Option A: let `WakingUp` finish → `override --to hibernate`; Option B: `suspend` to halt remaining stages).
- Update `website/docs/user-guides/plan-suspension.md`, `website/docs/user-guides/web-ui.md`, `website/docs/reference/rest-api.md`, `website/docs/concepts/hibernateplan.md`, and `docs/proposals/0010-control-intent-priority.md`.
- Regenerate `website/docs/user-guides/cli.md` (via CLI docs generator).
- Add/update User Journey documentation in `docs/user-journey/` covering mid-hibernation halt & rollback (direct revert, suspend-then-revert, and mid-`WakingUp` workaround).

### 8. Verification (targeted unit & UI tests — no E2E unless explicitly requested)
- `go test ./internal/provider/processor/plan/state/...`
- `go test ./internal/validationwebhook/...`
- `go test ./internal/api/server/...`
- `go test ./cmd/kubectl-hibernator/cli/revert/...`
- `cd ui && npm test && npm run build`
- *(Do NOT run `test/e2e/...` without explicit user confirmation.)*
