# Notification Cost Saving Projection & Realization — Implementation Plan

- **Spec:** `docs/superpowers/specs/2026-12-26-notification-cost-savings-design.md`
- **Date:** 2026-12-26

---

## Tasks

### 1. Notification payload & Webhook DTO (`internal/notification/sink/`)
- Add `CostSummary` struct to `internal/notification/sink/sink.go` and `CostSummary *CostSummary` (`json:"costSummary,omitempty"`) to `sink.Payload`.
- Re-export `type CostSummary = sink.CostSummary` in `internal/notification/types.go` if helpful for callers.
- Add `webhookCostSummary` DTO to `internal/notification/sink/webhook/config.go` and map `CostSummary` in `toWebhookContext`.
- Add unit tests in `internal/notification/sink/webhook/webhook_test.go`.

### 2. Cost projector helpers (`internal/cost/`)
- Add `ProjectProgress(plan, cm, connectors, completedTargets, now) *CycleCostSummary` (or return `*sink.CostSummary`? Better: keep `internal/cost` free of `internal/notification` imports! Define `cost.NotificationCostSummary` or reuse a small struct in `internal/cost` and map to `sink.CostSummary` in `state_notify.go`).
  - `ProjectProgress`: runs `projectTargets`, sums `HourlySavingsUSD` for targets in `completedTargets`, computes `ProjectedWeeklyUSD` and `ProjectedMonthlyUSD` from `computeScheduledOffHoursPerWeek`, counts `CompletedTargets`, `EstimatedTargets`, `TotalTargets`, sets `Partial`. Returns `nil` when no completed targets are estimable.
  - `ProjectCycleRealization`: runs `projectTargets`, looks up `ExecutionHistory` entry for `cycleID`, resolves `start` (`ShutdownExecution.FinishedAt` → `StartedAt` → latest finished execution) and `end` (`WakeupExecution.StartedAt` → `FinishedAt` → `now`), computes `HibernatedHours` and `RealizedSavingsUSD`. Returns `nil` when no estimable hourly rate or no resolvable start time.
- Add `internal/cost/registry.go` exporting `DefaultExecutorRegistry() *executor.Registry` (or move from `internal/api/server/cost.go`) so both `cmd/controller/app` and `internal/api/server` share one registry definition.
- Add unit tests in `internal/cost/projector_test.go`.

### 3. Controller & state processor wiring
- Add `CostProjector *cost.Projector` to:
  - `provider.ProviderOptions` (`internal/provider/processor/`)
  - `plan.Worker` (`internal/provider/processor/plan/worker.go`)
  - `state.Config` and `state.state` (`internal/provider/processor/plan/state/state.go`)
- In `cmd/controller/app/app.go`:
  - Construct `costCatalog` and `costProjector := cost.NewProjector(costCatalog, cost.DefaultExecutorRegistry())` once at startup (before `setupControllerComponents` and `setupAPIServer`).
  - Pass `costProjector` into both `provider.ProviderOptions.CostProjector` and `server.Config.CostProjector` (reusing the same catalog instance so there is only one load from disk).
- In `internal/provider/processor/plan/state/state_notify.go`:
  - Have `enrichConnectorInfo` also return a `cost.ConnectorLookup` populated from the `CloudProvider` / `K8SCluster` objects it already fetches (zero extra API calls!).
  - Add `s.enrichCostSummary(ctx, plan, &payload, connectors)`:
    - Trigger only for:
      - `EventExecutionProgress` with `Operation == "shutdown"` → `ProjectProgress` (completed targets from `plan.Status.Executions`).
      - `EventSuccess` with `Operation == "shutdown"` → `ProjectProgress` (all completed targets).
      - `EventSuccess` with `Operation == "wakeup"` → `ProjectCycleRealization` for `plan.Status.CurrentCycleID`.
    - Read the restore ConfigMap (`restore.ConfigMapName(plan.Name)`) via `s.APIReader`; ignore errors (log at `V(1)`).
    - Map result to `*sink.CostSummary` with a concise disclaimer.
  - Call `enrichCostSummary` in `notifyHook` and `executionProgressPostHook`.
- Add unit tests in `internal/provider/processor/plan/state/state_notify_test.go`.

### 4. Sink rendering (`slack`, `telegram`)
- **Slack (`internal/notification/sink/slack/`):**
  - Update `layout.go`:
    - Add helper `costSummaryLine(cs *sink.CostSummary) string` (formats `projection` and `realization`, appends `(partial)` when `Partial`).
    - Include in `summaryLine()`, `threadRootSummaryLine()`, and `ExecutionProgress` thread replies.
    - Add disclaimer context line when `Kind == "realization"`.
  - Update `default.gotmpl` with matching fallback lines.
  - Add unit tests in `layout_test.go` / `slack_test.go`.
- **Telegram (`internal/notification/sink/telegram/`):**
  - Update `default.gotmpl` to render `.CostSummary` for both `projection` and `realization` (omitted when nil).
  - Add unit tests in `telegram_test.go`.

### 5. Verification (targeted unit tests only)
- `go test ./internal/cost/...`
- `go test ./internal/notification/sink/...`
- `go test ./internal/provider/processor/plan/state/...`
- `go test ./cmd/controller/app/...`
- Do NOT run E2E tests (`test/e2e/...`).
