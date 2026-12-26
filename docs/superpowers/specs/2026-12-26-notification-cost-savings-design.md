# Notification Cost Saving Projection & Realization — Design Spec

- **Date:** 2026-12-26
- **Status:** implemented
- **Components:** `internal/cost`, `internal/provider/processor/plan/state`, `internal/notification/sink`, `internal/notification/sink/slack`, `internal/notification/sink/telegram`, `internal/notification/sink/webhook`, `cmd/controller/app`
- **Related:** `docs/superpowers/specs/2026-12-11-cost-projection-design.md`, `docs/superpowers/specs/2026-12-15-aws-rate-catalog-runtime-design.md`

---

## 1. Intent & Scope

Surface best-effort cost savings directly in **notifications** (Slack, Telegram, Webhook) so teams see:

1. **Progressive projection during Hibernating:** As each target completes during shutdown (`EventExecutionProgress`) and when shutdown finishes (`EventSuccess`), accumulate the estimated hourly savings across completed targets so the message progresses until all targets are done.
2. **Realization summary on WakeUp completion:** When wakeup finishes (`EventSuccess`), report the estimated realized savings for the completed cycle (`total estimated hourly rate × actual hibernated duration`), clearly framed as a best-effort estimate.

### Decisions
- **Notification-first:** Start with Slack, Telegram, and Webhook sinks. Web UI changes are out of scope for this iteration.
- **Compute on the fly (no CRD status changes):** Derive figures from `RestoreData` ConfigMap, connector region metadata, `Plan.Status.Executions`, and `Plan.Status.ExecutionHistory`. No changes to `api/v1alpha1` CRDs.
- **Plan-level cycle duration for wakeup:** Compute duration from `ShutdownExecution.FinishedAt` (or fallback) to `WakeupExecution.StartedAt`/`FinishedAt`, multiplied by total estimated hourly rate across the plan's targets.
- **Reuse existing pricing engine:** Wire the already-constructed `costCatalog` (`cost.Pricer`) from `cmd/controller/app/app.go` into a shared `cost.Projector` injected into the plan state processor.

### Non-Goals
- Persisting cost figures in `HibernatePlan.Status` or a historical database ledger.
- Web UI / API changes (`internal/api/server`, `ui/`).
- Per-target shutdown-to-wakeup duration summation.
- Non-compute cloud costs (storage, snapshots, RI/Savings Plan discounts).

---

## 2. Notification Payload Extension (`internal/notification/sink/sink.go`)

Add an optional, omitempty `CostSummary` struct to `sink.Payload` (and mirror it in `webhookContext` for Webhook JSON output):

```go
// CostSummary carries best-effort cost projection or cycle realization figures
// attached to notification events when a CostProjector is configured and at
// least one target is estimable (or in-flight during shutdown).
type CostSummary struct {
	// Kind is "projection" (during/after shutdown) or "realization" (after wakeup).
	Kind string `json:"kind"`

	// Currency is the rate card currency code (e.g., "USD").
	Currency string `json:"currency"`

	// HourlySavingsUSD is the accumulated hourly savings of completed estimable
	// targets (for projection) or all estimable targets (for realization).
	HourlySavingsUSD float64 `json:"hourlySavingsUSD"`

	// ProjectedWeeklyUSD is HourlySavingsUSD × scheduled off-hours per week.
	ProjectedWeeklyUSD float64 `json:"projectedWeeklyUSD,omitempty"`

	// ProjectedMonthlyUSD is ProjectedWeeklyUSD × (30 / 7).
	ProjectedMonthlyUSD float64 `json:"projectedMonthlyUSD,omitempty"`

	// CompletedTargets is the number of targets in Completed state (projection).
	CompletedTargets int `json:"completedTargets,omitempty"`

	// EstimatedTargets is the number of targets included in HourlySavingsUSD.
	EstimatedTargets int `json:"estimatedTargets"`

	// TotalTargets is the total number of targets in the plan.
	TotalTargets int `json:"totalTargets"`

	// HibernatedHours is the actual elapsed duration of the completed cycle
	// (populated for realization on wakeup EventSuccess).
	HibernatedHours float64 `json:"hibernatedHours,omitempty"`

	// RealizedSavingsUSD is HourlySavingsUSD × HibernatedHours
	// (populated for realization on wakeup EventSuccess).
	RealizedSavingsUSD float64 `json:"realizedSavingsUSD,omitempty"`

	// Partial is true when some targets are unsupported, lack pricing data, or
	// have unpriced SKUs so figures represent a lower bound / subset.
	Partial bool `json:"partial,omitempty"`

	// Disclaimer is a short best-effort note (e.g., On-Demand list prices).
	Disclaimer string `json:"disclaimer,omitempty"`
}
```

On `sink.Payload`:

```go
	// CostSummary carries best-effort cost savings projection (hibernating) or
	// cycle realization (wakeup completion). Nil when unavailable or not applicable.
	CostSummary *CostSummary `json:"costSummary,omitempty"`
```

On `sink.TargetInfo` (also exposed via `TargetExecution` on `ExecutionProgress`):

```go
// TargetCost carries compact best-effort cost figures for a single target
// (without SKU-level unit details).
type TargetCost struct {
	Status              string  `json:"status"`
	HourlySavingsUSD    float64 `json:"hourlySavingsUSD,omitempty"`
	ProjectedMonthlyUSD float64 `json:"projectedMonthlyUSD,omitempty"`
	RealizedSavingsUSD  float64 `json:"realizedSavingsUSD,omitempty"`
}
```

---

## 3. Cost Computation Helpers (`internal/cost/projector.go`)

Extend `cost.Projector` with two focused methods that reuse `projectTargets`, `computeScheduledOffHoursPerWeek`, and `RoundFloat`:

1. **`ProjectProgress(plan, cm, connectors, completedTargets, now)`** — used during `Hibernating` (`EventExecutionProgress` and shutdown `EventSuccess`):
   - Runs `projectTargets` against the plan's live `RestoreData` ConfigMap.
   - Filters summation to targets present in `completedTargets` (when `completedTargets != nil`; on shutdown `EventSuccess`, all completed targets are included).
   - Computes:
     - `HourlySavingsUSD` = sum of `tp.HourlySavingsUSD` for completed estimable targets.
     - `ProjectedWeeklyUSD` = `HourlySavingsUSD × weeklyOffHours`.
     - `ProjectedMonthlyUSD` = `ProjectedWeeklyUSD × (30 / 7)`.
     - `CompletedTargets` = count of completed targets in the operation.
     - `EstimatedTargets` = count of completed targets with `HourlySavingsUSD > 0`.
     - `TotalTargets` = `len(plan.Spec.Targets)`.
     - `Partial` = true if any completed target is `unsupported`/`partial`/`no_data` or `pricingData.Status != PricingStatusReady`.
   - Returns `nil` when `completedTargets` has zero completed targets or no pricing data exists yet (Wait: if targets are completed and none are estimable, returning `nil` keeps messages clean without noisy `$0.00/hr` lines).

2. **`ProjectCycleRealization(plan, cm, connectors, cycleID, now)`** — used on wakeup `EventSuccess`:
   - Runs `projectTargets` against the plan's `RestoreData` ConfigMap (still unlocked/preserved before `postWakeupCleanup` unlocks it; `postWakeupCleanup` runs after status send).
   - Resolves cycle duration:
     - Find the `ExecutionHistory` entry matching `cycleID`.
     - `start` = `ShutdownExecution.FinishedAt` (fallback: `ShutdownExecution.StartedAt`, or latest finished shutdown execution).
     - `end` = `WakeupExecution.StartedAt` (fallback: `WakeupExecution.FinishedAt`, or `now`).
     - `hibernatedHours = max(0, end.Sub(start).Hours())`.
   - Computes:
     - `HourlySavingsUSD` = total estimated hourly rate across estimable targets.
     - `HibernatedHours` = `RoundFloat(hibernatedHours, 2)`.
     - `RealizedSavingsUSD` = `RoundFloat(hourly * hibernatedHours, 2)`.
     - `EstimatedTargets`, `TotalTargets`, `Partial`.
   - Returns `nil` if `agg.totalHourly == 0` or `start` cannot be resolved.

> **Note on ordering in `wakingUpState.finalize`:**
> In `state_wakingup.go`, `buildPayload` runs inside the status `PostHook`, and `postWakeupCleanup` runs right after `Send(...)`. Because `RestoreManager.UnlockRestoreData` only marks `IsLive: false` (it preserves `State`), `ProjectCycleRealization` can read the `RestoreData` ConfigMap reliably whether `IsLive` is `true` or `false`.

---

## 4. Wiring into Controller & State Processor

1. **`cmd/controller/app/app.go`:**
   - Construct `costProjector := cost.NewProjector(costCatalog, defaultCostExecutorRegistry())` (reuse the same helper currently in `internal/api/server` or move `defaultCostExecutorRegistry()` to a shared location like `internal/cost` or `internal/executor`).
   - Pass `costProjector` into both the API server (`server.Config.CostProjector`) and the plan processor (`state.Config.CostProjector`).

2. **`internal/provider/processor/plan/state/state.go` & `state_notify.go`:**
   - Add optional `CostProjector *cost.Projector` field to `state.Config` and `state`.
   - Add a best-effort helper `s.enrichCostSummary(ctx, plan, &payload)` called inside `notifyHook` and `executionProgressPostHook`:
     - No-op when `s.CostProjector == nil` or `s.APIReader == nil`.
     - Trigger only for:
       - `EventExecutionProgress` when `Operation == shutdown` → `ProjectProgress` (accumulating targets whose `State == ExecutionStateCompleted`).
       - `EventSuccess` when `Operation == shutdown` → `ProjectProgress` (all completed targets).
       - `EventSuccess` when `Operation == wakeup` → `ProjectCycleRealization` for `plan.Status.CurrentCycleID`.
     - Reads the restore ConfigMap (`restore.ConfigMapName(plan.Name)`) and minimal `ConnectorLookup` (reusing already-fetched `CloudProvider`/`K8SCluster` objects from `enrichConnectorInfo` so we don't issue duplicate API calls!).
     - Errors are logged at `V(1)` and silently ignored so cost enrichment never blocks or fails notifications.

---

## 5. Sink Rendering

All sinks treat `CostSummary` as optional and omit the section when `nil`:

1. **Slack (`internal/notification/sink/slack/`):**
   - **Block Kit (`layout.go`):**
     - On `threadRootSummaryLine()` and `summaryLine()`:
       - When `Kind == "projection"`:
         `*Est. Savings Progress:* ~$X.XX/hr (~$Y.YY/mo) • N/M targets`
         (with `(partial)` suffix when `Partial == true`).
       - When `Kind == "realization"`:
         `*Est. Savings Realized:* ~$Z.ZZ over H.Hh (~$X.XX/hr)`
         (with `(partial)` suffix when `Partial == true`, plus short context disclaimer: `_Best-effort estimate using On-Demand compute list prices._`).
     - On `ExecutionProgress` thread replies (`layout.go`): include the updated cumulative `~$X.XX/hr (N/M targets)` line when present.
   - **Default Go template (`default.gotmpl`):** matching concise lines for non-Block-Kit fallback.

2. **Telegram (`internal/notification/sink/telegram/default.gotmpl`):**
   - When `.CostSummary` is set:
     - `projection`: `💰 <b>Est. Savings Progress:</b> ~$X.XX/hr (~$Y.YY/mo) • N/M targets`
     - `realization`: `💰 <b>Est. Savings Realized:</b> ~$Z.ZZ over H.Hh (~$X.XX/hr)` + short italic disclaimer.

3. **Webhook (`internal/notification/sink/webhook/config.go`):**
   - Add `CostSummary *webhookCostSummary` (`json:"costSummary,omitempty"`) to `webhookContext` and map it in `toWebhookContext`.
   - Webhook consumers receive structured numeric fields directly.

---

## 6. Testing Strategy

- **Unit tests (`internal/cost/`):**
  - `ProjectProgress` with 0 completed, partial completed (1 of 2), all completed, unsupported target mix, and missing `RestoreData`.
  - `ProjectCycleRealization` with normal `ShutdownExecution.FinishedAt` → `WakeupExecution.StartedAt`, fallback timestamps, zero-duration clamping, and missing `ShutdownExecution`.
- **Unit tests (`internal/provider/processor/plan/state/`):**
  - `enrichCostSummary` produces `projection` on shutdown `EventExecutionProgress` / `EventSuccess`, `realization` on wakeup `EventSuccess`, `nil` on `Start`/`Failure`/when `CostProjector == nil`, and ignores reader errors.
- **Unit tests (`internal/notification/sink/{slack,telegram,webhook}/`):**
  - Rendering assertions for both `projection` (with/without `Partial`) and `realization`, plus omission when `CostSummary == nil`.
