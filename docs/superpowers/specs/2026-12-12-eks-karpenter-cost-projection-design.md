# EKS & Karpenter Cost Projection — Design Specification & Requirements

- **Date:** 2026-12-12
- **Status:** implemented
- **Components:** `internal/executor/eks`, `internal/executor/karpenter`, `internal/cost`, `internal/api/server`, `ui/`
- **Depends on:** [2026-12-11-cost-projection-design.md](2026-12-11-cost-projection-design.md) (`CostFootprinter`, embedded AWS rate card, `Projector`)

---

## 1. Context & Scope

The initial Cost Projection prototype supports `ec2`, `rds`, and synthetic `noop` demo footprints. This specification extends best-effort AWS On-Demand compute cost projections to **Kubernetes node-level executors**:

1. **EKS Managed Node Groups** (`internal/executor/eks`)
2. **Karpenter NodePools** (`internal/executor/karpenter`)

### Explicit Non-Goal: `WorkloadScaler`
`workloadscaler` is **deliberately excluded**. In clusters running Karpenter (or EKS Managed Node Groups), workloads run on top of nodes already accounted for by `karpenter` or `eks`. Estimating pod-level costs alongside node-level executors would double-count compute savings, and scaling replicas alone does not directly stop cloud billing unless underlying nodes terminate. `workloadscaler` continues to report `status: "unsupported"` (*Not estimable*).

---

## 2. Requirements

### Functional Requirements
- **FR-1 (EKS Node Group Footprint):** During `eks` shutdown, capture instance type(s), capacity type (`ON_DEMAND` / `SPOT`), and OS (`linux` / `windows`) alongside existing scaling sizes (`desired`, `min`, `max`, `wasScaled`) in `NodeGroupState`, with backward-compatible `omitempty` fields.
- **FR-2 (Karpenter Live Node Snapshot):** During `karpenter` shutdown, capture the live EC2 node inventory managed by each `NodePool` (grouped by `instance-type`, `capacity-type`, and `os`) immediately *before* deleting the `NodePool`, storing it in `NodePoolState` (`omitempty`).
- **FR-3 (`K8SCluster` Region Resolution):** Extend `cost.Projector` and API server loaders (`cost.go`, `status_board.go`) to resolve AWS region for targets backed by a `K8SCluster` connector (`spec.eks.region`, falling back to `spec.providerRef` → `CloudProvider.spec.aws.region`, then `--cost-default-region` / `us-east-1`).
- **FR-4 (Spot Capacity Pricing Adjustment):** Support a configurable `capacityType:spot` attribute multiplier in `internal/cost/rates/aws.json` (default `0.35`, representing ~65% average Spot discount vs On-Demand) and display `Spot` clearly in the UI SKU attribute labels so Spot-heavy fleets are not wildly overstated at full On-Demand list price.
- **FR-5 (Zero New IAM / RBAC Permissions):** Neither executor may require new AWS IAM actions or Kubernetes RBAC verbs beyond what `Requires()` already declares.
- **FR-6 (Non-Fatal Metadata Enrichment):** Any failure to read optional node labels (e.g., transient K8s API error or missing label) MUST NOT fail hibernation shutdown; degrade gracefully to fallback metadata or `no_data`.
- **FR-7 (Exclusion & Already-Zero Guards):**
  - Respect `restore.Skipped` (operator-excluded keys).
  - EKS node groups with `wasScaled == false` or `desired == 0` emit zero units.
  - Karpenter NodePools with zero running nodes at capture time emit zero units (`no_data` with a clear note).
- **FR-8 (No Double-Counting with EKS Control Plane):** Exclude the AWS EKS control plane fee (`$0.10/hr`), because hibernating node groups or Karpenter NodePools does not stop the control plane charge.

### Non-Functional Requirements
- **NFR-1 (Backward Compatibility):** Existing Restore ConfigMaps written before this change decode without error; targets lacking the new fields report `no_data` cleanly until the next hibernation cycle captures them.
- **NFR-2 (Deterministic Output):** `ExtractCostUnits` returns units in deterministic sorted order (`ResourceKey`, `SKU`, `capacityType`, `os`).
- **NFR-3 (Pricing Reuse):** Both `eks` and `karpenter` emit `Provider: "aws"`, `Service: "ec2"`, reusing the existing EC2 rate card and `regionOverrides` extension point with zero duplicated SKU tables.

---

## 3. Shared Infrastructure Changes

### 3.1 `K8SCluster` Region Resolution (`internal/cost/projector.go`, `internal/api/server/`)

Currently `Projector.ProjectPlan` accepts `cloudProviders map[string]CloudProvider` and only checks `target.ConnectorRef.Kind == "CloudProvider"`. (`eks` already uses `CloudProvider`, whereas `karpenter` uses `K8SCluster`.)

**Design:**
- Introduce a lightweight `ConnectorRegions` lookup (or pass `k8sClusters map[string]hibernatorv1alpha1.K8SCluster` alongside `cloudProviders`) into `Projector.ProjectPlan` and `Projector.SummarizeFleet`:
  - **Region resolution precedence (per target):**
    1. Explicit `?region=` query override
    2. If `ConnectorRef.Kind == "CloudProvider"`: `CloudProvider.Spec.AWS.Region`
    3. If `ConnectorRef.Kind == "K8SCluster"`:
       a. `K8SCluster.Spec.EKS.Region` (when `Spec.EKS != nil && Spec.EKS.Region != ""`)
       b. `K8SCluster.Spec.ProviderRef` → referenced `CloudProvider.Spec.AWS.Region` (defaulting namespace to the `K8SCluster`'s namespace)
       c. *(Future GCP)* `K8SCluster.Spec.GKE.Location`
    4. Server default region (`--cost-default-region`, defaults to `"us-east-1"`)
- Update `rawStatusBoardSnapshot` (`internal/api/server/status_board.go`) to also cache `K8SClusters map[string]hibernatorv1alpha1.K8SCluster` (note: `watch.go` already bumps the view cache epoch on `K8SCluster` changes).
- Update `internal/api/server/cost.go` (`loadPlanConnectors`) to load referenced `K8SCluster`s and any transitive `ProviderRef` `CloudProvider`s.

### 3.2 Spot Multiplier & UI Attribute Formatting

- **`internal/cost/rates/aws.json`** (`services.ec2.attributeMultipliers`):
  ```json
  "attributeMultipliers": {
    "os:windows": 1.85,
    "capacityType:spot": 0.35
  }
  ```
  - `capacityType:on-demand` (or omitted) has implicit multiplier `1.0`.
  - Users extending the rate card via `MergeOverlay(...)` can override `"capacityType:spot"` if their fleet's empirical Spot savings differ.
- **`ui/src/lib/views/cost.ts`** (`formatUnitAttributes`):
  - Render `Spot` when `attrs.capacityType === "spot"` (e.g., `m6i.large × 4 (Spot)` or `Windows · Spot`).
  - Keep disclaimer clear that Spot pricing uses a rough ~65% discount heuristic over On-Demand list price.

---

## 4. Executor 1: EKS Managed Node Groups (`internal/executor/eks`)

### 4.1 Available Data & Permissions
- `Requires()` already declares `ConnectorKindCloudProvider` (`aws`) and `eks:DescribeNodegroup` on Shutdown.
- `scaleNodeGroupToZero()` (`internal/executor/eks/eks.go:443`) already calls `eksClient.DescribeNodegroup(...)`, which returns:
  - `desc.Nodegroup.ScalingConfig.DesiredSize` (already saved)
  - `desc.Nodegroup.InstanceTypes` (`[]string`, e.g., `["m6i.large"]` or mixed types)
  - `desc.Nodegroup.CapacityType` (`types.CapacityTypesOnDemand` / `types.CapacityTypesSpot`)
  - `desc.Nodegroup.AmiType` (`types.AMITypes` — `"WINDOWS_..."` indicates Windows, otherwise Linux)
- When `k8sClient != nil` (already constructed when `AwaitCompletion.Enabled` or available via EKS token), listing K8s nodes with label selector `eks.amazonaws.com/nodegroup=<ngName>` provides exact per-SKU counts for mixed-instance node groups via `node.kubernetes.io/instance-type`.

### 4.2 Restore State Extension (`NodeGroupState`)
```go
type NodeGroupState struct {
	DesiredSize    int32          `json:"desired"`
	MinSize        int32          `json:"min"`
	MaxSize        int32          `json:"max"`
	WasScaled      bool           `json:"wasScaled"`
	InstanceTypes  []string       `json:"instanceTypes,omitempty"`  // from DescribeNodegroup
	InstanceCounts map[string]int `json:"instanceCounts,omitempty"` // exact SKU -> node count when observed via K8s nodes
	CapacityType   string         `json:"capacityType,omitempty"`   // "on-demand" | "spot"
	OS             string         `json:"os,omitempty"`             // "linux" | "windows"
}
```

### 4.3 Capture Behavior During `Shutdown()`
1. From `desc.Nodegroup` (always available, zero extra AWS calls):
   - Copy `desc.Nodegroup.InstanceTypes` into `state.InstanceTypes`.
   - Normalize `desc.Nodegroup.CapacityType`: `"SPOT"` → `"spot"`, otherwise `"on-demand"`.
   - Derive `state.OS`: if `strings.HasPrefix(string(desc.Nodegroup.AmiType), "WINDOWS_")` → `"windows"`, else `"linux"`.
2. Best-effort exact mixed-instance breakdown (only if `wasScaled && k8sClient != nil`):
   - List nodes with `LabelSelector: fmt.Sprintf("eks.amazonaws.com/nodegroup=%s", ngName)`.
   - Count `node.Labels["node.kubernetes.io/instance-type"]` into `state.InstanceCounts`.
   - On error, log at `V(1)` and proceed without failing shutdown.

### 4.4 `ExtractCostUnits(restore executor.RestoreData) []executor.CostUnit`
- Iterate keys in sorted order, skipping any key in `restore.Skipped`.
- Unmarshal `NodeGroupState`; skip if `!state.WasScaled || state.DesiredSize <= 0`.
- Build shared `attrs`:
  - `"os"`: `state.OS` (default `"linux"`)
  - `"capacityType"`: `state.CapacityType` (default `"on-demand"`)
- Determine SKU counts:
  1. If `len(state.InstanceCounts) > 0`: emit one `CostUnit` per sorted SKU with `Quantity: count`.
  2. Else if `len(state.InstanceTypes) > 0`: emit one `CostUnit` using `SKU: state.InstanceTypes[0]` and `Quantity: int(state.DesiredSize)` (covers single-type node groups accurately and provides a best-effort estimate for mixed node groups when K8s nodes weren't listed).
  3. Else: emit nothing (e.g., Launch Template-only node group without observed K8s nodes → target reports `no_data` with note).
- All emitted units use `Provider: executor.CostProviderAWS`, `Service: executor.CostServiceEC2`.

---

## 5. Executor 2: Karpenter NodePools (`internal/executor/karpenter`)

### 5.1 Available Data & Permissions
- `Requires()` (`internal/executor/karpenter/karpenter.go:103-114`) **already declares**:
  - `ConnectorKind: K8SCluster`
  - `Shutdown`: `karpenter.sh/nodepools` (`get`, `list`, `delete`) and `nodes` (`list`)
- Every EC2 node provisioned by Karpenter carries standard labels:
  - `karpenter.sh/nodepool`: owning `NodePool` name
  - `node.kubernetes.io/instance-type`: exact EC2 SKU (e.g., `c6i.2xlarge`, `m6g.xlarge`)
  - `karpenter.sh/capacity-type`: `"on-demand"` or `"spot"`
  - `kubernetes.io/os`: `"linux"` or `"windows"`

### 5.2 Restore State Extension (`NodePoolState`)
```go
// CapturedNodeGroup summarizes running nodes managed by a Karpenter NodePool
// at shutdown time for best-effort cost projection.
type CapturedNodeGroup struct {
	InstanceType string `json:"instanceType"`
	CapacityType string `json:"capacityType,omitempty"` // "on-demand" | "spot"
	OS           string `json:"os,omitempty"`           // "linux" | "windows"
	Count        int    `json:"count"`
}

type NodePoolState struct {
	Name          string              `json:"name"`
	Spec          map[string]any      `json:"spec"`
	Labels        map[string]string   `json:"labels,omitempty"`
	CapturedNodes []CapturedNodeGroup `json:"capturedNodes,omitempty"`
}
```

### 5.3 Capture Behavior During `Shutdown()`
- In `scaleDownNodePool()` (`internal/executor/karpenter/karpenter.go:423`), **after** reading the `NodePool` and **before** calling `Delete(...)`:
  1. Best-effort list nodes matching `LabelSelector: fmt.Sprintf("karpenter.sh/nodepool=%s", nodePoolName)`.
  2. Group nodes by `(instanceType, capacityType, os)`:
     - Skip nodes lacking `node.kubernetes.io/instance-type`.
     - Normalize `capacityType`: `"spot"` if `karpenter.sh/capacity-type == "spot"`, else `"on-demand"`.
     - Normalize `os`: `"windows"` if `kubernetes.io/os == "windows"`, else `"linux"`.
  3. Sort groups deterministically by `(InstanceType, CapacityType, OS)` and attach to `state.CapturedNodes`.
  4. On any error listing nodes (or nil typed client in unit tests), log at `V(1)` and continue deleting the `NodePool` without failing shutdown.
- During `WakeUp()`, `restoreNodePool()` ignores `CapturedNodes` completely (only uses `Spec` and `Labels`), preserving full restore compatibility.

### 5.4 `ExtractCostUnits(restore executor.RestoreData) []executor.CostUnit`
- Iterate keys in sorted order, skipping any key in `restore.Skipped`.
- Unmarshal `NodePoolState`; skip if `len(state.CapturedNodes) == 0`.
- For each `CapturedNodeGroup` with `InstanceType != "" && Count > 0`:
  - Emit:
    ```go
    executor.CostUnit{
        ResourceKey: key,
        Provider:    executor.CostProviderAWS,
        Service:     executor.CostServiceEC2,
        SKU:         g.InstanceType,
        Quantity:    g.Count,
        Attributes: map[string]string{
            "os":           normalizeOS(g.OS),
            "capacityType": normalizeCapacityType(g.CapacityType),
        },
    }
    ```
- If a `NodePool` had `0` running nodes at shutdown time, `CapturedNodes` is empty and `Projector` reports `TargetStatusNoData` (zero false savings).

---

## 6. Edge Cases & Acceptance Criteria

| Edge Case | Expected Behavior |
|---|---|
| EKS node group already at `desired=0` (`wasScaled=false`) | Emits 0 units → does not inflate projected savings |
| EKS mixed-instance node group (`InstanceTypes: ["m6i.large", "m5.large"]`) | Uses exact `InstanceCounts` when K8s node listing succeeds; falls back to `InstanceTypes[0] × DesiredSize` otherwise |
| EKS Launch Template node group with empty `InstanceTypes` and K8s node list unavailable | Emits 0 units → `no_data` with note |
| Karpenter NodePool with mixed On-Demand + Spot nodes | Emits separate `CostUnit`s per `(sku, capacityType, os)`; Spot units get `capacityType:spot` multiplier (`0.35`) and `(Spot)` UI tag |
| Karpenter NodePool on `K8SCluster` using `spec.eks.region` | Resolves `spec.eks.region` without needing `?region=` override |
| Karpenter NodePool on `K8SCluster` using `spec.providerRef` only | Follows `ProviderRef` to `CloudProvider.spec.aws.region` |
| Karpenter NodePool with `0` running nodes at shutdown | `CapturedNodes` empty → `no_data` ($0) |
| Operator excludes a NodeGroup or NodePool via Restore Explorer | Key in `restore.Skipped` → excluded from `ExtractCostUnits` |
| Pre-upgrade Restore ConfigMap (no `instanceTypes` / `capturedNodes`) | Decodes cleanly, reports `no_data` until next hibernation cycle |
| Plan containing both `karpenter` and `workloadscaler` | `karpenter` is `estimated`; `workloadscaler` stays `unsupported` (*Not estimable*) → zero double-counting |

---

## 7. Implementation Checklist (Planned Files)

- **Pricing & Region Resolution:**
  - `internal/cost/rates/aws.json` — add `"capacityType:spot": 0.35` to `services.ec2.attributeMultipliers`
  - `internal/cost/projector.go` & `internal/cost/projector_test.go` — add `K8SCluster` region resolution (`spec.eks.region` → `spec.providerRef`)
  - `internal/api/server/cost.go`, `internal/api/server/status_board.go`, `internal/api/server/cost_test.go` — load/cache `K8SClusters` alongside `CloudProviders`
- **EKS Executor:**
  - `internal/executor/eks/eks.go` — enrich `NodeGroupState` during `scaleNodeGroupToZero`, implement `CostFootprinter`
  - `internal/executor/eks/cost_test.go` (new) — unit tests for On-Demand, Spot, Windows, mixed `InstanceCounts`, fallback to `InstanceTypes[0]`, `wasScaled=false`, and `Skipped`
- **Karpenter Executor:**
  - `internal/executor/karpenter/karpenter.go` — add `CapturedNodeGroup` to `NodePoolState`, best-effort snapshot `karpenter.sh/nodepool=<name>` nodes before deletion, implement `CostFootprinter`
  - `internal/executor/karpenter/cost_test.go` (new) — unit tests for mixed On-Demand/Spot/OS grouping, empty pool, `Skipped`, and non-fatal node-list failure during shutdown
- **UI Polish:**
  - `ui/src/lib/views/cost.ts` & `ui/src/lib/views/__tests__/cost.test.ts` — format `capacityType: "spot"` as `Spot` in unit attribute labels
