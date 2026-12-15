# Cost Projection

Cost projection estimates how much AWS compute cost a `HibernatePlan` avoids while it is hibernated. It is part of the [Web UI](../user-guides/web-ui.md): the status board shows **Est. monthly savings** for the fleet, and each plan's detail page shows an **Estimated Savings Opportunity** panel.

It needs `hibernator-api`, so it is available when `apiServer.enabled` is set in the Helm chart (the `--enable-api-server` flag).

## What It Estimates

The estimate is the **compute cost avoided while the plan is hibernated**: the hourly price of the instances, nodes and databases that hibernation stopped, multiplied by the hours the schedule keeps them stopped.

!!! note "A best-effort estimate, not a bill"
    The figures are built from public AWS list prices and the state saved at the last hibernation. They do not read your AWS bill, Cost Explorer or any discount you hold. Use them to compare plans and to see roughly what hibernation is worth, not to reconcile an invoice.

Only AWS compute is covered: EC2 instances, EKS managed node group nodes, Karpenter nodes and RDS instances. Storage, snapshots, data transfer and other non-compute charges are not included.

## How It Is Calculated

For every target in a plan, Hibernator works out a region, a list of billable units and an hourly price, then scales the total by the schedule.

### 1. Resolve the region

The first rule that applies wins:

1. The **Pricing region** selector in the plan's cost panel (the `region` query parameter of the cost projection API). It applies to every target of that plan.
2. The region of the target's connector:
    - `CloudProvider`: `spec.aws.region`.
    - `K8SCluster`: `spec.eks.region`, or when that is empty, the region of its `providerRef` `CloudProvider`.
3. The default region, `--cost-default-region` (`us-east-1` unless you change it).

By default the selector is on **Auto**, which prices each target in its own connector's region.

### 2. Read the billable units

Units come from the restore data saved at the last hibernation (the `hibernator-restore-<plan>` ConfigMap), not from a live AWS query. Only resources that were running when hibernation started count: a stopped instance, a node group already at zero or a resource marked **Excluded** in the restore data contributes nothing.

| Executor | What becomes a unit |
|----------|---------------------|
| `ec2` | Each running instance: instance type and operating system (Windows or Linux) |
| `eks` | Each managed node group that was scaled down: instance type, node count, capacity type, operating system |
| `karpenter` | Each group of nodes the NodePool had: instance type, node count, capacity type, operating system |
| `rds` | Each running DB instance: instance class, engine, Multi-AZ. For an Aurora cluster, each member instance class, with the cluster's engine |
| `noop` | Only synthetic units attached to its restore entries, for demos |
| `workloadscaler` | Nothing: reported as **Not estimable** |

Each target gets a status in the panel:

| Status | Meaning |
|--------|---------|
| **Estimated** | Every unit was priced |
| **Partial** | Some units were not found in the price data (the note says how many); they add nothing to the total |
| **No snapshot** | The plan has not hibernated yet, or the snapshot holds no running billable resource |
| **Not estimable** | The executor does not expose billable compute data |

The panel's badge says where the snapshot comes from: **Live hibernation snapshot** while the data was captured at the hibernation that is still in effect, **Last captured snapshot** after wakeup has used it, and **Awaiting first hibernation** when there is none.

### 3. Price each unit

The hourly rate of a unit is the official AWS on-demand rate for that exact combination, per unit and before multiplying by the quantity:

- **EC2, EKS and Karpenter nodes:** region, instance type and operating system (Linux or Windows).
- **RDS:** region, instance class, engine and Multi-AZ.

There are no regional multipliers or estimated surcharges: if AWS has no rate for the combination in that region, the unit is left unpriced and the target is **Partial**.

For **Spot** capacity the on-demand rate is reduced by the discount that the AWS Spot Instance Advisor reports for the same instance type, region and operating system, and the unit is tagged **Spot −N%**. When the advisor has no entry, the on-demand rate is used as an upper bound and the unit is tagged **On-demand price (spot data unavailable)**.

### 4. Scale by the schedule

```text
hourly savings   = sum of unit rate × quantity
weekly savings   = hourly savings × scheduled off-hours per week
monthly savings  = weekly savings × 30/7
```

- Scheduled off-hours per week is the time the plan's base schedule keeps it hibernated over the next 7 days, in the plan's time zone.
- Only the base schedule counts. [Schedule exceptions](schedule-exceptions.md) are not reflected, so an active Extend or Suspend exception does not change the weekly and monthly figures.

### 5. Track the current cycle

While a plan is **Hibernated** and its snapshot is live, the panel adds two figures:

- **Saved this cycle**: hourly savings × the hours since the hibernation finished.
- **Projected until wakeup**: hourly savings × the hours from then until the next scheduled wakeup. Unlike the weekly and monthly figures, this one follows active exceptions, because they move the wakeup.

## Where the Prices Come From

Every rate comes from an official AWS source, packaged offline in CI rather than downloaded at runtime. Hibernator reads a curated, pre-built cost model (`schemaVersion: v1`) from local disk (`--cost-rates-dir`) and never contacts AWS pricing endpoints at runtime.

The cost model is produced by the dedicated `hibernator-cost-model` repository and published as a dated OCI image (`ghcr.io/ardikabs/hibernator-cost-model:v1-YYYYMMDD`, plus the floating `:v1` tag) built during CI from:

- The **AWS Price List** bulk files for Amazon EC2 and Amazon RDS.
- The **AWS Spot Instance Advisor** data file.

At startup, each controller replica loads all valid region files from `--cost-rates-dir` read-only into memory. Inside the directory (and under `/rates` in the OCI image), the layout is:

```text
<cost-rates-dir>/
  manifest.json
  aws/
    <region>.json
```

The footer of the cost panel shows the rate card version recorded in the loaded data, for example `rate card 2026-12-14`.

### Upgrading the cost model

Because prices are loaded once at startup from the mounted OCI image, refreshing rates is a standard Helm/image upgrade:

1. Bump `apiServer.costModel.image.tag` to the newer `ghcr.io/ardikabs/hibernator-cost-model` release tag.
2. Roll the controller `Deployment` (e.g., via `helm upgrade`).

For air-gapped clusters, mirror `ghcr.io/ardikabs/hibernator-cost-model:<tag>` to your private container registry alongside the operator images and set `apiServer.costModel.image.repository` accordingly.

## Graceful Degradation

Pricing is best-effort: a missing cost model or an absent region never prevents the controller from starting or reconcilers from running.

| Situation | What the UI shows |
|-----------|-------------------|
| No cost model is mounted, or no region files could be loaded | Plan detail page: `Pricing data is unavailable. No estimate yet.`<br>Status Board KPI: `Pricing data unavailable` (with `—` instead of `$0`). |
| A target's region is absent from the cost model, while the default region is loaded | `Pricing data for <region> is unavailable — showing us-east-1 prices.` The target shows `Fallback (us-east-1)` as its price source and a `fallback: us-east-1` region label. |

The **Pricing region** selector lists only regions present in the loaded cost model.

## Requirements and Configuration

Because the cost model is delivered as an OCI image, the controller needs **zero outbound internet access** at runtime and keeps its read-only root filesystem.

### Kubernetes delivery options

In the Helm chart, `apiServer.costModel.mountMode` controls how `ghcr.io/ardikabs/hibernator-cost-model` is mounted at `apiServer.costModel.dir` (default `/var/lib/hibernator/cost-model`):

| `mountMode` | Kubernetes requirement | How it works |
|-------------|------------------------|--------------|
| `initContainer` *(default)* | All supported Kubernetes versions (< 1.35 fallback) | An init container (`cost-model-init`) copies `/rates` from `ghcr.io/ardikabs/hibernator-cost-model` into an `emptyDir` (`emptyDirSizeLimit: 32Mi`), which is mounted read-only into the controller container. |
| `imageVolume` | Kubernetes 1.35+ / containerd 2.2+ (KEP-4639) | Mounts the OCI image directly as a read-only Kubernetes `image` volume (`subPath: rates`) with zero init container and no `emptyDir`. |
| `none` | Any | Disables chart-managed volume mounting so you can supply your own volume at `apiServer.costModel.dir` or run without a cost model. |

### Flags and Helm values

| Flag | Environment variable | Default | Helm value |
|------|----------------------|---------|------------|
| `--cost-default-region` | `COST_DEFAULT_REGION` | `us-east-1` | `apiServer.costDefaultRegion` |
| `--cost-rates-dir` | `COST_RATES_DIR` | `cost-rates` next to the controller binary | `apiServer.costModel.dir` (`/var/lib/hibernator/cost-model`) |

- `--cost-default-region` should be a valid AWS region code. An invalid value is logged as an error and `us-east-1` is used instead; the controller still starts because pricing is best effort.
- `--cost-rates-dir` is passed automatically by the chart when `apiServer.enabled=true` and `apiServer.costModel.enabled=true`. Set `apiServer.costModel.enabled=false` to disable mounting and flag injection altogether.

| Helm value | Default | Purpose |
|------------|---------|---------|
| `apiServer.costModel.enabled` | `true` | Pass `--cost-rates-dir` and mount the cost model volume when `apiServer.enabled=true`. |
| `apiServer.costModel.dir` | `/var/lib/hibernator/cost-model` | Directory where the cost model is mounted inside the controller container. |
| `apiServer.costModel.mountMode` | `initContainer` | Volume delivery mode: `initContainer`, `imageVolume`, or `none`. |
| `apiServer.costModel.image.repository` | `ghcr.io/ardikabs/hibernator-cost-model` | OCI image repository for the curated cost model. |
| `apiServer.costModel.image.tag` | `"v1"` | OCI image tag for the curated cost model (`"v1"` floating, or pin `"v1-YYYYMMDD"`). |
| `apiServer.costModel.image.pullPolicy` | `IfNotPresent` | Image pull policy for the cost model image. |
| `apiServer.costModel.emptyDirSizeLimit` | `32Mi` | Size limit of the `emptyDir` volume when `mountMode` is `initContainer`. |

Example using native OCI Image Volumes on Kubernetes 1.35+:

```yaml
apiServer:
  enabled: true
  costDefaultRegion: us-east-1
  costModel:
    mountMode: imageVolume
    image:
      tag: "v1-20261215"
```

## Operations

### Is it working

1. Open a plan that has hibernated at least once. If the panel shows no unavailable notice and its footer names a rate card date, the plan's region is priced.
2. Look at the controller logs under the `cost-model` logger:

    | Message | Meaning |
    |---------|---------|
    | `loaded cost model from disk` | Startup load succeeded (`regions`, `version`, `dir`). |
    | `cost model directory is not set; pricing unavailable` | `--cost-rates-dir` was empty; pricing is disabled. |
    | `failed to load cost model manifest; pricing unavailable` | `manifest.json` could not be parsed or has an unsupported `schemaVersion`. |
    | `failed to list cost model regions; pricing unavailable` | `<dir>/aws` could not be read. |
    | `skipping unreadable cost model slice` | A specific `aws/<region>.json` file could not be read or exceeded size bounds (`region`). |
    | `skipping rejected cost model slice` | A slice had an invalid `schemaVersion` or failed validation (`region`). |

3. Check the metrics on the controller's metrics endpoint (see the [metrics reference](../reference/metrics.md) for the endpoint):

    | Metric | Type | Labels | Meaning |
    |--------|------|--------|---------|
    | `hibernator_cost_rates_panics_total` | counter | `routine` | Panics recovered in the pricing path (`price`, `set_slice`). The controller keeps running; any non-zero value is a bug to report. |

### Common situations

| What you see | Likely cause |
|--------------|--------------|
| `Pricing data is unavailable. No estimate yet.` | No cost model directory was mounted, `manifest.json` has an unsupported `schemaVersion`, or `aws/` contains no valid region slices. Check the `cost-model` logs and verify `apiServer.costModel.enabled` and `mountMode`. |
| `Pricing data for <region> is unavailable — showing us-east-1 prices.` | The target's region is not included in the mounted cost model tag, or its slice failed validation at startup. |
| Pod fails to start with `mountMode: imageVolume` | The cluster or container runtime does not support KEP-4639 OCI Image Volumes (requires Kubernetes 1.35+ / containerd 2.2+). Switch `apiServer.costModel.mountMode` to `initContainer`. |

## Known Limitations

!!! note "Prices are fixed to the mounted cost model tag"
    Prices reflect the AWS Price List and Spot Advisor snapshot captured when the mounted `ghcr.io/ardikabs/hibernator-cost-model` tag was built. AWS updates list prices periodically, and the controller does not check AWS at runtime. Instance types or pricing updates published after that release show as unmatched (making targets **Partial**) until you upgrade `apiServer.costModel.image.tag`.

!!! note "Discounts and non-compute costs are not modelled"
    Reserved Instances, Savings Plans, Enterprise discounts and other negotiated or commitment pricing are not modelled, so a plan covered by them can have its savings **overstated**. Storage, snapshots, data transfer and other non-compute costs are not included. EKS control plane fees are not included either: hibernation does not stop them.

!!! note "Spot Advisor data is an approximation"
    The Spot discount comes from the data file behind the AWS Spot Instance Advisor. AWS publishes it but does not document it as an API, so its format can change. The discount is an average over a rolling period, and the file may lag behind current Spot prices. Treat Spot savings as indicative.

!!! note "Spot capacity is only known for EKS and Karpenter"
    The EC2 executor does not record whether an instance is a Spot Instance, so EC2 instances are always priced on-demand. The EKS executor (node group capacity type) and the Karpenter executor (the `karpenter.sh/capacity-type` node label) record it. Any capacity type other than `spot` is priced on-demand.

!!! note "Some instances and databases are left unpriced or approximated"
    - **EC2:** only Linux and Windows on-demand rates for shared tenancy, with no pre-installed software, are read, from the price list's "Compute Instance" product family. Bare-metal types (`*.metal`) are not priced. Any non-Windows instance is priced as Linux, so a Red Hat or SUSE instance is priced without its licence fee.
    - **RDS:** these engines are priced: `mysql`, `postgres`, `mariadb`, `aurora-mysql`, `aurora-postgresql`, `sqlserver-ex`, `sqlserver-web`, `sqlserver-se`, `sqlserver-ee` and `oracle-se2`. The SQL Server and Oracle rows are the "License included" ones. Everything else is left unpriced, in particular `oracle-ee` (its price rows cannot be told apart from the other Oracle editions) and `custom-*` engines (no public price-list rows). An Oracle Standard Two instance that uses its own licence is priced at the "License included" rate.
    - **RDS:** "Multi-AZ (readable standbys)" rows and Aurora I/O-Optimized rows are not read, and the executor does not record the Aurora storage type, so Aurora clusters are priced at the standard instance rate.
    - An unpriced unit makes its target **Partial**, and it adds nothing to the total.

!!! note "Fleet totals are approximate"
    The status board total uses each plan's base schedule only and ignores exceptions. It is cached for about 30 seconds, so a change may take that long to show. The time a plan spends shutting down and waking up is not subtracted: the whole scheduled off-hours window counts.

## See Also

- [Web UI](../user-guides/web-ui.md)
- [Executors](executors.md)
- [Connectors](connectors.md)
- [Schedule Exceptions](schedule-exceptions.md)
- [Metrics reference](../reference/metrics.md)
