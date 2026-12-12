# Best-Effort Cost Projection Opportunity — Design Spec

- **Date:** 2026-12-11
- **Status:** implemented
- **Components:** `internal/executor` (`ec2`, `rds`, optional `CostFootprinter`), `internal/cost`, `internal/api/server`, `internal/api/auth`, `api/openapi/v1`, `ui/`
- **Related:** `docs/superpowers/specs/2026-11-29-webui-value-features-design.md` (P4 light prototype), `internal/executor/access.go` (`ConnectorRequirer` pattern), `internal/restore/manager.go`

---

## 1. Intent & Scope

Provide users with a **best-effort, rough cost savings projection** in the Hibernator Web UI (Console) derived from `RestoreData` captured during hibernation and the plan's schedule—without requiring a historical cost ledger or Postgres database.

### Goals
- **Opt-in per executor:** Extend the executor capability model so executors that observe billable compute SKUs (`ec2`, `rds` in v1) can declare their cost footprint, while executors without direct billing parameters (`karpenter`, `workloadscaler`, `eks`, `noop`) are transparently reported as *not estimable*.
- **Region-aware & parameterized pricing:** Default to **`us-east-1`** AWS On-Demand compute list prices, automatically resolve each target's actual region from its `CloudProvider` connector (`spec.aws.region`), support an on-demand `?region=` override in the UI/API, and structure the embedded rate card (`us-east-1` base + per-region multipliers) with an explicit `regionOverrides` layer for future exact per-region SKU pricing.
- **Visible in both `Active` and `Hibernated` states:** Because `RestoreManager` preserves captured `State` after wakeup (`IsLive: false`), projections remain visible while a plan is `Active` (using the last captured snapshot) and show live current-cycle progress while `Hibernated`.
- **Console / Web UI first:** Surface on both the **Status Board** (fleet-wide monthly opportunity KPI + per-plan estimate) and **Plan Detail** (per-target SKU breakdown + interactive region selector). `kubectl-hibernator` CLI stays operationally focused and out of scope for v1.

### Non-Goals (Deferred)
- Historical cost tracking over time / cost ledger (depends on P2 Postgres ledger).
- Non-compute cloud costs (EBS/RDS storage, snapshots, NAT gateways, EKS control plane fee) or RI/Savings Plan/EDP discounts.
- Live AWS Pricing API calls from runner pods (runners remain air-gapped with zero new IAM permissions).
- Cost estimation for `karpenter`, `workloadscaler`, `eks`, `gke`, `cloudsql`, or `noop` in v1.

---

## 2. Executor Capability Extension (`internal/executor/cost.go`)

Mirroring the existing optional `ConnectorRequirer` interface in `internal/executor/access.go`:

```go
// CostUnit represents a single billable compute unit captured by an executor.
type CostUnit struct {
	ResourceKey string            `json:"resourceKey"`
	Provider    string            `json:"provider"`             // e.g. "aws"
	Service     string            `json:"service"`              // e.g. "ec2", "rds"
	SKU         string            `json:"sku"`                  // e.g. "m6i.large", "db.r6g.xlarge"
	Quantity    int               `json:"quantity"`             // >= 1
	Attributes  map[string]string `json:"attributes,omitempty"` // e.g. os, engine, multiAZ
}

// CostFootprinter is optionally implemented by executors that can translate
// their RestoreData into billable CostUnits for best-effort cost projection.
type CostFootprinter interface {
	ExtractCostUnits(restore RestoreData) []CostUnit
}
```

### Executor Updates (v1)

1. **EC2 (`internal/executor/ec2`):**
   - Extend `InstanceState` (backward-compatible `omitempty` fields):
     ```go
     type InstanceState struct {
     	InstanceID   string `json:"instanceId"`
     	WasRunning   bool   `json:"wasRunning"`
     	InstanceType string `json:"instanceType,omitempty"`
     	Platform     string `json:"platform,omitempty"` // "windows" if Windows, else "" (Linux)
     }
     ```
   - Populate `InstanceType: string(inst.InstanceType)` and `Platform: string(inst.Platform)` during `Shutdown()` from the existing `DescribeInstances` response (zero extra AWS API calls).
   - Implement `ExtractCostUnits(restore)`:
     - Skip entries present in `restore.Skipped`, entries where `!WasRunning`, or entries missing `InstanceType`.
     - Emit `CostUnit{ResourceKey: key, Provider: "aws", Service: "ec2", SKU: state.InstanceType, Quantity: 1, Attributes: {"os": osAttr}}` (`"windows"` vs `"linux"`).

2. **RDS (`internal/executor/rds`):**
   - Extend `DBInstanceState` (`InstanceType` is already captured!):
     ```go
     type DBInstanceState struct {
     	InstanceId   string           `json:"instanceId"`
     	WasRunning   bool             `json:"wasRunning"`
     	SnapshotId   string           `json:"snapshotId,omitempty"`
     	InstanceType string           `json:"instanceType,omitempty"`
     	Engine       string           `json:"engine,omitempty"`
     	MultiAZ      bool             `json:"multiAZ,omitempty"`
     	Outcome      operationOutcome `json:"-"`
     }
     ```
   - Populate `Engine` and `MultiAZ` in `instanceStrategy.Stop()` from the existing `DescribeDBInstances` response (zero extra API calls).
   - Extend `DBClusterState`:
     ```go
     type DBClusterState struct {
     	ClusterId           string           `json:"clusterId"`
     	WasRunning          bool             `json:"wasRunning"`
     	SnapshotId          string           `json:"snapshotId,omitempty"`
     	Engine              string           `json:"engine,omitempty"`
     	MemberInstanceTypes []string         `json:"memberInstanceTypes,omitempty"`
     	Outcome             operationOutcome `json:"-"`
     }
     ```
   - In `clusterStrategy.Stop()`, populate `Engine: aws.ToString(cluster.Engine)` and capture member `DBInstanceClass` values best-effort via `DescribeDBInstances` filtered by `db-cluster-id` (non-fatal on error so shutdown never fails due to metadata enrichment).
   - Implement `ExtractCostUnits(restore)`:
     - For `instance:*` entries: emit `CostUnit` (`Service: "rds"`, `SKU: state.InstanceType`, `Quantity: 1`, `Attributes: {"engine": state.Engine, "multiAZ": strconv.FormatBool(state.MultiAZ)}`) when `WasRunning && InstanceType != ""`.
     - For `cluster:*` entries: group `MemberInstanceTypes` by SKU and emit one `CostUnit` per distinct SKU with `Quantity: count` when `WasRunning && len(MemberInstanceTypes) > 0`.

3. **Other Executors (`karpenter`, `workloadscaler`, `eks`, `noop`, `gke`, `cloudsql`):**
   - Do not implement `CostFootprinter` in v1. The API type-asserts `exec.(executor.CostFootprinter)` and marks those targets `status: "unsupported"`.

---

## 3. Extensible Region-Aware Rate Card (`internal/cost/`)

### Layered Rate Card Schema (`internal/cost/rates/aws.json`, `//go:embed`)

Supports **Option A (`us-east-1` base + per-region multipliers)** today while natively reserving **`regionOverrides`** for exact per-region SKU rates (or future external rate-card overlays) with zero lookup code changes:

```json
{
  "provider": "aws",
  "version": "2026-12",
  "currency": "USD",
  "defaultRegion": "us-east-1",
  "regionMultipliers": {
    "us-east-1": 1.00,
    "us-east-2": 1.00,
    "us-west-1": 1.12,
    "us-west-2": 1.00,
    "ca-central-1": 1.11,
    "eu-west-1": 1.09,
    "eu-west-2": 1.12,
    "eu-central-1": 1.15,
    "eu-north-1": 1.04,
    "ap-south-1": 1.08,
    "ap-southeast-1": 1.20,
    "ap-southeast-2": 1.24,
    "ap-northeast-1": 1.26,
    "ap-northeast-2": 1.18,
    "sa-east-1": 1.50
  },
  "services": {
    "ec2": {
      "baseRates": { "...": 0.0 },
      "attributeMultipliers": {
        "os:windows": 1.85
      },
      "regionOverrides": {}
    },
    "rds": {
      "baseRates": { "...": 0.0 },
      "attributeMultipliers": {
        "multiAZ:true": 2.0,
        "engine:aurora-postgresql": 1.12,
        "engine:aurora-mysql": 1.12,
        "engine:sqlserver-ex": 1.40,
        "engine:sqlserver-web": 1.75,
        "engine:sqlserver-se": 2.40,
        "engine:oracle-se2": 2.10
      },
      "regionOverrides": {}
    }
  }
}
```

### Lookup Precedence (`Pricer.PriceUnit(unit, region)`)
1. **Exact per-region SKU** (`services[svc].regionOverrides[region][sku]`) → `source: "exact-region"`
2. **Base `us-east-1` SKU × `regionMultipliers[region]`** (when `region` is known) → `source: "region-multiplier"`
3. **Base `us-east-1` SKU × `1.0`** (when `region` is empty or unlisted) → `source: "default-region-fallback"`, `fallbackRegion: "us-east-1"`
4. Multiply by any matching `attributeMultipliers` (`key:value`, e.g., `multiAZ:true`, `os:windows`, licensed RDS engines).
5. If SKU is absent from both `regionOverrides` and `baseRates` → `matched: false`, `source: "unknown"`.

### Region Resolution Precedence (per target)
1. Explicit on-demand `?region=<aws-region>` query parameter (when provided by UI/API caller)
2. Target's referenced `CloudProvider.spec.aws.region` (when `connectorRef.kind == "CloudProvider"`)
3. Server configured default region (`--cost-default-region`, defaults to `"us-east-1"`)
4. Rate card baseline (`"us-east-1"`)

---

## 4. Projection Engine (`internal/cost/projector.go`)

Stateless calculation given `(plan, restoreConfigMap, cloudProviders, activeExceptions, now, regionOverride)`:

1. **Scheduled Off-Hours (Base Schedule — shown even while `Active`):**
   - Evaluate 7 days of base schedule via `scheduler.ComputeTimeline(weekStart, weekStart+7d, baseWindows, tz, nil)` and sum durations where `EffectiveState == TimelineStateHibernated`.
   - `scheduledOffHoursPerWeek` = summed hours (capped to `[0, 168]`).
   - `projectedWeeklyUSD = hourlySavingsUSD * scheduledOffHoursPerWeek`.
   - `projectedMonthlyUSD = projectedWeeklyUSD * (30.0 / 7.0)`.
   - Using base schedule over a canonical 7-day window keeps projections deterministic, fast for fleet-wide Status Board aggregation, and unaffected by transient one-off exceptions.

2. **Current Cycle Progress (populated when `plan.Status.Phase == Hibernated` and `dataFreshness == "live"`):**
   - `hibernatedSince`: latest shutdown execution `FinishedAt` (falling back to `plan.Status.LastTransitionTime`).
   - `nextWakeUpAt`: next `WakeUp` transition via `scheduler.ComputeNextEvent(clock, plan.Spec.Schedule, activeExceptions)` (accounts for active exceptions).
   - `elapsedHours = max(0, now - hibernatedSince)` → `savedSoFarUSD = hourlySavingsUSD * elapsedHours`.
   - `projectedCycleHours = max(elapsedHours, nextWakeUpAt - hibernatedSince)` → `projectedCycleUSD = hourlySavingsUSD * projectedCycleHours`.

3. **Target Coverage States:**
   - `estimated`: Executor implements `CostFootprinter`, restore data has ≥1 running resource, all units priced.
   - `partial`: Some units priced, at least one SKU unknown (or missing `instanceType` from a pre-v1.9 capture).
   - `no_data`: Executor supports cost projection (`ec2`/`rds`), but no restore snapshot exists yet (or 0 running resources captured).
   - `unsupported`: Executor does not implement `CostFootprinter` (`karpenter`, `workloadscaler`, `eks`, `noop`).

4. **Data Freshness:**
   - `live`: At least one estimable target has `restore.Data.IsLive == true`.
   - `last_captured`: Restore state exists from a completed cycle (`IsLive == false`, e.g., plan is currently `Active`).
   - `none`: No restore state captured for any estimable target yet.

---

## 5. API Contract & AuthZ

### 5.1 New Endpoint: `GET /api/v1/plans/{namespace}/{name}/cost-projection`
- **Query params:** `region` (optional string — overrides connector/default region on demand).
- **Casbin AuthZ (`internal/api/auth/route.go`):** `route(http.MethodGet, "/plans/{namespace}/{name}/cost-projection", scoped(ResourcePlans, ActionGet))` — no new RBAC policy lines required.
- **Response (`PlanCostProjection`):**
  - `currency` (`"USD"`), `rateCardVersion`, `defaultRegion`, `appliedRegionOverride`, `supportedRegions[]`
  - `hourlySavingsUSD`, `projectedWeeklyUSD`, `projectedMonthlyUSD`, `scheduledOffHoursPerWeek`
  - `currentCycle` (optional: `hibernatedSince`, `nextWakeUpAt`, `elapsedHours`, `savedSoFarUSD`, `projectedCycleHours`, `projectedCycleUSD`)
  - `estimatedTargets`, `totalTargets`, `dataFreshness`, `capturedAt`
  - `targets[]`: `target`, `executor`, `status`, `region`, `fallbackRegion`, `hourlySavingsUSD`, `projectedMonthlyUSD`, `units[]`, `note`

### 5.2 Status Board Extension (`GET /api/v1/status-board`)
- Extend `rawStatusBoardSnapshot` in `internal/api/server/status_board.go` to also include `CloudProviders map[string]hibernatorv1alpha1.CloudProvider` (already watched by `watch.go` for epoch invalidation).
- Add optional `costProjection` (`FleetCostSummary`) to `FleetSummary`:
  - `currency`, `hourlySavingsUSD`, `projectedMonthlyUSD`, `estimatedPlans`, `totalPlans`, `defaultRegion`
- Add optional `costSummary` (`PlanCostSummary`) to `StatusBoardItem`:
  - `hourlySavingsUSD`, `projectedMonthlyUSD`, `region`, `estimatedTargets`, `totalTargets`, `dataFreshness`

---

## 6. Web UI Integration (`ui/`)

1. **Status Board (`ui/src/app/(dashboard)/page.tsx`):**
   - Add an **"Est. Monthly Savings"** KPI card to the fleet KPI strip (e.g., `~$1,240/mo` with subtitle `3 of 8 plans estimable`) and a compact monthly estimate display per estimable plan row.
2. **Plan Detail (`ui/src/app/(dashboard)/plans/[namespace]/[name]/page.tsx`):**
   - Add `<CostProjectionPanel />` (`ui/src/components/cost-projection-panel.tsx`):
     - Fetches `GET /api/v1/plans/{ns}/{name}/cost-projection` (passing `?region=` when the user selects a custom AWS region in the on-demand region selector).
     - Displays headline metrics: `Est. Savings / hr`, `Projected / month` (shown even while `Active`, labeled with `CapturedAt` freshness), and when `Hibernated`: `Saved this cycle` / `Projected until wakeup`.
     - Displays per-target SKU breakdown (`ec2`, `rds` instance types, count, region, `$/hr`) and transparently lists non-estimable targets (`karpenter`, `workloadscaler`, `eks`, `noop`) as *"Not estimable"*.
     - Includes clear best-effort disclaimer: *"Rough estimate using AWS On-Demand compute list prices (excludes storage, snapshots, and RI/Savings Plan discounts)."*

---

## 7. Files to Create / Modify

- **Executor & Cost Engine (Go):**
  - `internal/executor/cost.go` (new)
  - `internal/executor/ec2/ec2.go`, `internal/executor/ec2/ec2_test.go`
  - `internal/executor/rds/rds.go`, `internal/executor/rds/instance_strategy.go`, `internal/executor/rds/cluster_strategy.go`, `internal/executor/rds/rds_test.go`
  - `internal/cost/rates/aws.json` (new, embedded)
  - `internal/cost/pricer.go`, `internal/cost/pricer_test.go` (new)
  - `internal/cost/projector.go`, `internal/cost/projector_test.go` (new)
- **API Server & OpenAPI:**
  - `api/openapi/v1/openapi.yaml` → regenerate `internal/api/v1/gen.go` & `ui/src/lib/api/schema.d.ts`
  - `internal/api/auth/route.go`, `internal/api/auth/route_test.go`
  - `internal/api/server/server.go`, `internal/api/server/cost.go` (new), `internal/api/server/cost_test.go` (new), `internal/api/server/status_board.go`, `internal/api/server/status_board_test.go`
  - `cmd/controller/app/app.go` (wire `--cost-default-region` + executor registry / pricer into API server)
- **Web UI (`ui/`):**
  - `ui/src/lib/api/types.ts`
  - `ui/src/lib/views/cost.ts` + `ui/src/lib/views/__tests__/cost.test.ts` (new)
  - `ui/src/components/cost-projection-panel.tsx` + `ui/src/components/__tests__/cost-projection-panel.test.tsx` (new)
  - `ui/src/app/(dashboard)/page.tsx` (fleet KPI card + per-plan estimate)
  - `ui/src/app/(dashboard)/plans/[namespace]/[name]/page.tsx` (mount `<CostProjectionPanel />`)
  - `ui/src/app/globals.css` (styling matching existing dashboard tokens)
