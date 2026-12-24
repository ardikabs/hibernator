# Design: ScheduleException `awake` Alias, `suspend` Deprecation, and Removal of `extend`

**Date:** 2026-12-24
**Type:** API & UX Refinement
**Status:** Approved

## 1. Problem Statement

Operators frequently confuse the three current `ScheduleException` types (`extend`, `suspend`, `replace`):

1. **`extend` is inverted and redundant**: Users often read `extend` as *"extend uptime / running hours"*, whereas it actually adds more off-hours hibernation. Every `extend` use case (holiday shutdowns, wider off-hours, one-off extra shutdowns) is already expressible — and usually clearer — with `replace`.
2. **`suspend` collides with `HibernatePlan.spec.suspend`**: On a `HibernatePlan`, `spec.suspend: true` (and `suspend-until`) *pauses* reconciliation and freezes a hibernated plan in `Hibernated`. On a `ScheduleException`, `type: suspend` does the opposite: it carves out active hours and **actively wakes up** hibernated resources.

## 2. Goals & Decisions

1. **Remove `extend` immediately**:
   - Admission validation rejects `type: extend` with an explicit migration message suggesting `replace`.
   - Remove `extend` from the CRD, OpenAPI schema, scheduler evaluation pipeline (`applyExtend`), timeline layers, CLI, and Web UI.
2. **Introduce `awake` as the canonical carve-out type**:
   - `awake` carries the exact semantics previously named `suspend` (prevent hibernation / wake resources during specified windows, supports `leadTime` and `targetOverrides`, forbids `executionOverride`).
3. **Retain `suspend` as a deprecated alias for `awake`**:
   - Existing and newly submitted `type: suspend` resources continue to function identically to `awake` across admission, scheduler, timeline, state machine, API, CLI, and Web UI.
   - Admission webhook (`ValidateCreate` and `ValidateUpdate`), CLI (`kubectl hibernator exception create`), and Web UI emit a clear deprecation warning advising migration from `suspend` to `awake`.
4. **Canonical normalization in runtime logic (no drift)**:
   - Centralize `IsAwake()` and `Canonical()` helpers on `ExceptionType` (both `api/v1alpha1` and `internal/scheduler`) so `awake` and `suspend` are guaranteed to behave identically everywhere—including collision detection (`awake` + `suspend` on overlapping windows is a same-type conflict!).

## 3. Detailed Design by Layer

### 3.1 CRD & API Types (`api/v1alpha1/scheduleexception_types.go`)

- Update `ExceptionType`:
  ```go
  // ExceptionType defines the type of schedule exception.
  // +kubebuilder:validation:Enum=awake;suspend;replace
  type ExceptionType string

  const (
      // ExceptionAwake keeps resources awake during specified windows (carve-out from hibernation).
      ExceptionAwake ExceptionType = "awake"
      // ExceptionSuspend is a deprecated alias for ExceptionAwake.
      // Deprecated: Use ExceptionAwake ("awake") instead.
      ExceptionSuspend ExceptionType = "suspend"
      // ExceptionReplace completely replaces the base schedule during the exception period.
      ExceptionReplace ExceptionType = "replace"
  )
  ```
- Remove `ExceptionExtend`.
- Add helper methods on `ExceptionType`:
  - `IsAwake() bool`: returns `t == ExceptionAwake || t == ExceptionSuspend`.
  - `Canonical() ExceptionType`: returns `ExceptionAwake` when `t.IsAwake()`, otherwise `t`.
- Update doc comments on `LeadTime`, `Windows`, `TargetOverrides`, and `ExecutionOverride` to reference `"awake"` (noting `"suspend"` as a deprecated alias).
- Regenerate CRDs and deepcopy via `make generate` (`config/crd/bases/` and `charts/hibernator/crds/`).

> **CRD schema vs. webhook rejection of `extend`**:
> Removing `extend` from `+kubebuilder:validation:Enum=awake;suspend;replace` gives clean OpenAPI/CRD schema validation (Kubernetes API server rejects `extend` with supported values `"awake", "suspend", "replace"`). Additionally, the validating webhook explicitly checks `string(exception.Spec.Type) == "extend"` and returns `"exception type 'extend' has been removed; use 'replace' instead"` so webhook unit tests, direct webhook invocations, and environments with relaxed schema validation also receive the tailored migration hint.
> *(Optional enhancement: add a CEL `+kubebuilder:validation:XValidation` rule if we also want the tailored suggestion message at CRD schema level when `type == 'extend'`.)*

### 3.2 Admission Webhook (`internal/validationwebhook/`)

**`scheduleexception_validator.go`**:
- `validateTypeSpecificFields`:
  - If `exception.Spec.Type == "extend"`: add `field.Invalid(spec.type, "extend", "exception type 'extend' has been removed; use 'replace' instead")`.
  - If `exception.Spec.Type == hibernatorv1alpha1.ExceptionSuspend`: append admission warning:
    `"exception type 'suspend' is deprecated and will be removed in a future release; migrate to 'awake'"`.
  - `leadTime` check: reject when `exception.Spec.LeadTime != "" && !exception.Spec.Type.IsAwake()`, with message `"leadTime is only valid when type is 'awake' (current type: %s)"`.
- `validateExecutionOverrides`:
  - Rule 1: check `if exception.Spec.Type.IsAwake()` — keep `executionOverride` forbidden (`"executionOverride is not allowed for 'awake' type exceptions"`), allow `targetOverrides`.
- `validateNoOverlappingExceptions`:
  - Compare `exception.Spec.Type.Canonical()` against `existing.Spec.Type.Canonical()`.
  - If canonical types are equal (including `awake` colliding with `suspend`), reject as a same-type collision!

**`types.go`**:
- Simplify `isAllowedTypePair(a, b)`:
  - Canonicalize both inputs (`a.Canonical()`, `b.Canonical()`).
  - Only `replace` + `awake` (in either order) is an allowed colliding cross-type pair.

### 3.3 Scheduler & Upcoming Timeline (`internal/scheduler/`)

**`schedule.go` & `evaluate.go`**:
- `scheduler.ExceptionType`:
  - Add `ExceptionAwake ExceptionType = "awake"`, keep `ExceptionSuspend ExceptionType = "suspend"` (deprecated alias), remove `ExceptionExtend`.
  - Add `IsAwake() bool` and `Canonical() ExceptionType`.
- `mergeByType(exceptions, t)`: match on `exc.Type.Canonical() == t.Canonical()` so any mix of `awake` and legacy `suspend` exceptions merges cleanly into one logical awake carve-out.
- `ScheduleEvaluator.Evaluate`:
  - Two-stage pipeline:
    1. **Base / Replace**: substitute `baseWindows` with `rep.Windows` when `rep != nil`.
    2. **Awake (carve-out)**: call `applyAwake` (or keep internal helper `applySuspend` renamed to `applyAwake`) when `awake != nil`.
  - Remove `applyExtend()`.
  - Defense-in-depth for upgrades: any pre-existing persisted `type: extend` exception left in etcd is ignored during evaluation (does not error the reconciler).

**`upcoming.go`**:
- Update timeline layer constants:
  - Replace `TimelineLayerSuspend` with `TimelineLayerAwake = "awake"`.
  - Remove `TimelineLayerExtend`.
- Simplify `classifySegment`: remove `hasExt` / `extend` branches; use `ExceptionAwake` (matching both `awake` and legacy `suspend` via canonicalization) and emit `TimelineLayerAwake` with cause `formatExceptionCause("awake", excName)`.
- Update `matchExceptionNames` and `excludeExceptionType` to compare via `Canonical()`.

### 3.4 Plan State Machine (`internal/provider/processor/plan/state/`)

- [`state.go`](file:///Users/ardika.saputro/Workstation/home/hibernator/internal/provider/processor/plan/state/state.go):
  - Rename `findActiveSuspendOverride` → `findActiveAwakeOverride` (or keep internal helper naming consistent) and change `(exc.Spec.Type == hibernatorv1alpha1.ExceptionSuspend) != wantAwake` → `exc.Spec.Type.IsAwake() != wantAwake`.
- [`state_execution.go`](file:///Users/ardika.saputro/Workstation/home/hibernator/internal/provider/processor/plan/state/state_execution.go):
  - In `validateRuntimeOverrides`: skip `exc.Spec.Type.IsAwake()` on the non-wakeup path (both `awake` and `suspend` are handled by the wakeup branch).

### 3.5 OpenAPI Contract & API Server (`api/openapi/v1/openapi.yaml`, `internal/api/`)

- `openapi.yaml`:
  - `ExceptionType` enum: `awake`, `suspend` (documented as deprecated alias for `awake`), `replace` (remove `extend`).
  - `TimelineLayer` enum: `base`, `awake`, `replace`, `active` (remove `extend`, rename `suspend` → `awake`).
- `internal/api/server/exceptions.go`:
  - `matchesExceptionFilter`: when filtering by `params.Type`, keep exact match for `suspend` (so operators can locate legacy `suspend` exceptions to migrate them), or decide whether `?type=awake` matches exact `awake` vs canonical. **Decision**: exact match by `exc.Spec.Type` so `?type=suspend` lets operators explicitly audit and migrate legacy exceptions, while `?type=awake` lists migrated ones.
  - Note: K8s admission warnings on `CreateException` / `UpdateException` are handled by the admission webhook when K8s processes the write; the API server rejects `extend` at OpenAPI deserialization/validation.
- Regenerate `internal/api/v1/gen.go` (`make generate-openapi`) and `ui/src/lib/api/schema.d.ts` (`npm run generate:api` in `ui/`).

### 3.6 CLI (`cmd/kubectl-hibernator/cli/exception/`)

- `create.go`:
  - `--type` accepts `awake` (canonical), `replace`, and `suspend` (deprecated alias).
  - If `--type extend`: return explicit error `"exception type 'extend' has been removed; use '--type replace' instead"`.
  - If `--type suspend`: emit CLI warning via `output.FromContext(ctx).Warning("exception type 'suspend' is deprecated and will be removed in a future release; migrate to '--type awake'")` and proceed.
  - `--lead-time`: valid when `exceptionType.IsAwake()` (error message: `"--lead-time is only valid with --type awake"`).
  - Update command `Long`, `Example`, and flag descriptions to use `awake` and `replace`.
- `helpers.go`:
  - `parseExceptionTypes` (used by `list --type`): accept `awake`, `suspend`, `replace`; reject `extend` with `"exception type 'extend' has been removed; use 'replace' instead"`.

### 3.7 Web UI (`ui/src/`)

- [`ui/src/lib/forms/validation.ts`](file:///Users/ardika.saputro/Workstation/home/hibernator/ui/src/lib/forms/validation.ts):
  - `leadTimeApplies(type)`: return `type === "awake" || type === "suspend"`.
- [`ui/src/components/exception-form.tsx`](file:///Users/ardika.saputro/Workstation/home/hibernator/ui/src/components/exception-form.tsx):
  - Default type for new exceptions: `"awake"`.
  - Dropdown options:
    - Always show `awake (keep environment awake during window)` and `replace (override base schedule completely)`.
    - Only show `suspend (deprecated: migrate to awake)` when editing an existing `suspend` exception (`initialException?.spec.type === "suspend"`).
  - When `exceptionType === "suspend"`, render a visible warning banner (`role="alert"`, `data-deprecated-suspend="true"`): *"The `suspend` exception type is deprecated. Switch to `awake` and save to migrate this exception."*
  - `withExecutionOverride`: drop `executionOverride` when `spec.type === "awake" || spec.type === "suspend"`.
  - Update lead-time hint copy to reference `awake`.
- [`ui/src/app/(dashboard)/exceptions/page.tsx`](file:///Users/ardika.saputro/Workstation/home/hibernator/ui/src/app/(dashboard)/exceptions/page.tsx):
  - `EXCEPTION_TYPES = ["awake", "replace", "suspend"]` (allowing users to filter for legacy `suspend` exceptions to migrate them).
  - Render a subtle `(deprecated)` label next to `suspend` in the type badge/column.
  - Update empty-state copy ("temporarily keep awake or replace a plan schedule").
- [`ui/src/lib/views/timeline.ts`](file:///Users/ardika.saputro/Workstation/home/hibernator/ui/src/lib/views/timeline.ts), [`ui/src/components/gantt-timeline.tsx`](file:///Users/ardika.saputro/Workstation/home/hibernator/ui/src/components/gantt-timeline.tsx), [`ui/src/app/globals.css`](file:///Users/ardika.saputro/Workstation/home/hibernator/ui/src/app/globals.css):
  - `LEGEND_LAYERS`: `["active", "base", "awake", "replace"]`.
  - `formatTimelineLayerLabel`: `"awake"` → `"Awake exception"`.
  - Replace `--layer-suspend` / `.gantt__segment--suspend` with `--layer-awake` / `.gantt__segment--awake`, and remove `--layer-extend` / `.gantt__segment--extend`.

### 3.8 E2E Tests, Kind Scenarios, Documentation & Unit Tests

- **Rename all suspend-exception-related internal identifiers, helpers, tests, and fixtures to `awake`** (while keeping `ExceptionSuspend = "suspend"` strictly as a deprecated alias that emits a migration warning and preserves compatibility for existing users).
- **Clean up E2E & kind test suites** (edit & compile-check only; do NOT execute `test/e2e/...`):
  - `test/e2e/testutil/builder.go`, `test/e2e/tests/schedule_exception.go`, `test/e2e/tests/target_override.go`, `test/e2e/tests/multi_window_schedule.go`: remove/convert `extend` test cases to `replace` (or verify `extend` rejection), and rename `suspend` exception test cases/builders to `awake`.
  - `test/kind/suite/testdata/scenarios/`: update `event-mode-overrides.yaml`, `weekend-subset-wakeup.yaml`, `suspend-scheduled-shutdown.yaml` to use `replace`/`awake`.
- Update all affected unit tests across `api/v1alpha1`, `internal/validationwebhook`, `internal/scheduler`, `internal/provider/processor`, `internal/api/server`, `cmd/kubectl-hibernator`, and `ui/src/`.
- Add dedicated test cases for:
  - Webhook rejects `extend` with migration suggestion to `replace`.
  - Webhook accepts `awake` with no warnings and accepts `suspend` with deprecation warning.
  - Webhook rejects colliding `awake` + `suspend` windows as a same-type conflict.
  - Webhook allows colliding `replace` + `awake` and `replace` + `suspend`.
  - Scheduler merges `awake` + `suspend` exceptions identically and ignores unknown legacy types gracefully.
  - State machine `Hibernated → WakingUp` target overrides apply identically for `awake` and `suspend`.
  - CLI rejects `--type extend`, warns on `--type suspend`, and accepts `--type awake` + `--lead-time`.
  - Web UI defaults to `awake`, omits `extend`, warns on legacy `suspend`, and updates timeline layers.
- Update user-facing docs (`website/docs/` and `docs/user-journey/`).

## 4. Verification Plan

1. `make generate` (CRDs + DeepCopy + Helm chart CRD sync + generated reference docs)
2. `make generate-openapi` (`internal/api/v1/gen.go`)
3. `cd ui && npm run generate:api` (`ui/src/lib/api/schema.d.ts`)
4. Targeted Go unit tests (no E2E):
   - `go test ./api/v1alpha1/... ./internal/validationwebhook/... ./internal/scheduler/... ./internal/provider/processor/... ./internal/api/... ./cmd/kubectl-hibernator/...`
5. Web UI verification:
   - `cd ui && npm run typecheck && npm run lint && npm run build && npx vitest run`
