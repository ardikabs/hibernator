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

Every rate comes from an official AWS source. Nothing is bundled with Hibernator, and no price is typed in by hand:

- The **AWS Price List** bulk files for Amazon EC2 and Amazon RDS, from `pricing.us-east-1.amazonaws.com`.
- The **AWS Spot Instance Advisor** data file, from `spot-bid-advisor.s3.amazonaws.com`.

The controller downloads them on its own, in the background, and never while serving a request:

- **Only the regions you use.** The wanted regions are the regions of your plans' targets plus the default region, which backs every stand-in price (see [What You See While Data Loads](#what-you-see-while-data-loads)). The list is re-evaluated at startup and every 5 minutes, so a plan that uses a new region is picked up within a few minutes. A region that no plan uses any more is no longer used, and its file stays on disk.
- **One download at a time**, the default region first, then the others in name order. A request never waits for a download.
- **Small files on disk.** The large price lists are streamed through a parser and never stored. What stays on disk is one small file per region, `<cost-rates-dir>/aws/<region>.json`, holding that region's rates and where they came from. A region's file is at most 2 MiB.
- **Downloaded once, then used as stored.** A region's rates are downloaded when it has no file, and from then on the stored file is used as it is. The controller does not check AWS for newer prices and never downloads a region again by itself. To refresh a region, see [Refreshing the rates](#refreshing-the-rates).
- **Failures never remove data.** A failed download is retried with a growing wait, from 1 minute up to 1 hour. A region that already has data keeps serving its last good rates meanwhile. A download whose result looks wrong, such as one that loses more than 10% of the instance types of the region's previous data, is rejected the same way.
- **Spot data is optional.** If the Spot Advisor file cannot be downloaded, the region is still built, without Spot discounts. It stays without them until it is refreshed.

The footer of the cost panel shows the rate card version, which is the publication date of the newest source file in use, for example `rate card 2026-12-14`.

### Refreshing the rates

Stored rates are never refreshed automatically, so refreshing is something you do on purpose:

- **One region:** delete its file, `<cost-rates-dir>/aws/<region>.json`.
- **All regions:** delete the files in `<cost-rates-dir>/aws/`, or the whole directory.

The controller notices the missing file at its next pass, within a few minutes, and downloads the region again. No restart is needed. Until the new download finishes, the old rates keep being used, and if the download fails they stay in use and the download is retried with the growing wait described above.

With the chart's default `emptyDir`, a pod restart loses the files, so restarting the pod refreshes every region. That is the simplest way to refresh in the default setup. With a PersistentVolumeClaim the files survive restarts, so delete them on the volume.

## What You See While Data Loads

When the controller starts, or when a plan first uses a region, its rates are not on disk yet. The estimate never blocks, and the panel says what it is doing instead of showing a silent number.

| Situation | What the panel shows |
|-----------|----------------------|
| The region's data is still downloading and the default region is ready | `Pricing data for ap-southeast-3 is still loading — showing us-east-1 prices.` The prices are the default region's, so treat the total as a stand-in. |
| Downloading the region's data failed and nothing older is on disk, default region ready | `Pricing data for ap-southeast-3 is unavailable — showing us-east-1 prices.` |
| Nothing can be priced yet and data is still downloading | `Pricing data is loading. No estimate yet.` |
| Nothing can be priced and downloading failed | `Pricing data is unavailable. No estimate yet.` |

With several regions the notice lists them, separated by commas. A target priced from the stand-in shows `Fallback (us-east-1)` as its price source and its region shows a `fallback: us-east-1` label.

On the status board, the **Est. monthly savings** card shows `—` instead of `$0` until a plan is priced, and reads **Awaiting pricing data** while the cause is region data that has not loaded. While any plan is on stand-in prices its hint adds: `Some plans use fallback region prices while their region data loads.`

The **Pricing region** selector lists only regions whose data has loaded.

## Requirements and Configuration

### Network

The controller needs **outbound HTTPS** to:

- `pricing.us-east-1.amazonaws.com`
- `spot-bid-advisor.s3.amazonaws.com`

Behind an egress proxy, set `HTTPS_PROXY` and `NO_PROXY` on the controller container. With the Helm chart, use `extraEnv`:

```yaml
extraEnv:
  - name: HTTPS_PROXY
    value: http://proxy.example.com:3128
  - name: NO_PROXY
    value: kubernetes.default.svc,.cluster.local
```

Keep destinations that must not go through the proxy, such as the Kubernetes API server, in `NO_PROXY`.

The controller also needs permission to list `HibernatePlan`, `CloudProvider` and `K8SCluster` resources to find the regions you use. The Helm chart already grants it.

### Download size

Rates are downloaded per region. The sizes below were measured on 2026-12-15 from the files' `Content-Length`:

| Download | Size |
|----------|------|
| `us-east-1`, EC2 price list | 485 MB |
| `us-east-1`, RDS price list | 32 MB |
| `ap-southeast-3`, EC2 price list | 145 MB |
| `ap-southeast-3`, RDS price list | 12 MB |
| Spot Advisor file (all regions, fetched once per round) | 1.2 MB |

The files are streamed and never stored, but they still cross the network: the first start needs **several hundred MB of traffic per region**. With the default region `us-east-1` and one more region such as `ap-southeast-3`, that is roughly 0.7 GB. Until a region has finished, the panel shows the loading notices above.

What a controller downloads depends on the default region. The wanted regions are the regions of your plans' targets plus the default region (`--cost-default-region`, `us-east-1` unless you change it; Helm `apiServer.costDefaultRegion`). `us-east-1` is therefore not downloaded unless it is the default region or a plan uses it. For example, with the default set to `ap-southeast-3` and every plan in that region, a replica downloads about 158 MB (EC2 145 MB, RDS 12 MB and the Spot Advisor file of about 1.2 MB). With `us-east-1` as the default it downloads about 517 MB plus the Spot Advisor file. Each extra region adds its own EC2 and RDS files, and every replica downloads its own copy. If your plans run in one region, set the default region to it.

### Flags and Helm values

| Flag | Environment variable | Default | Helm value |
|------|----------------------|---------|------------|
| `--cost-default-region` | `COST_DEFAULT_REGION` | `us-east-1` | `apiServer.costDefaultRegion` |
| `--cost-rates-dir` | `COST_RATES_DIR` | `cost-rates` next to the controller binary | `apiServer.costRates.dir`, `/var/cache/hibernator/cost-rates` |
| `--cost-rates-download` | `COST_RATES_DOWNLOAD` | `true` | `apiServer.costRates.download` |

- `--cost-default-region` should look like an AWS region code. A value that does not is logged as an error and `us-east-1` is used instead; the controller still starts, because pricing is best effort.
- `--cost-rates-download=false` is an off switch: nothing is fetched, only files already in the directory are used, and a region without a file reports pricing as unavailable. It is for clusters that block egress; see [Known Limitations](#known-limitations) for what that means for pricing.

The chart mounts the directory as the `cost-rates` volume, because the container's root filesystem is read-only:

| Helm value | Default | Purpose |
|------------|---------|---------|
| `apiServer.costRates.emptyDirSizeLimit` | `256Mi` | Size limit of the `emptyDir` behind the directory. The files are small, so this is ample. |
| `apiServer.costRates.persistence.existingClaim` | empty | Name of a PersistentVolumeClaim to use instead of the `emptyDir`. |

```yaml
apiServer:
  enabled: true
  costDefaultRegion: us-east-1
  costRates:
    persistence:
      existingClaim: hibernator-cost-rates
```

### Persistence and replicas

| Storage | Behaviour |
|---------|-----------|
| `emptyDir` (default) | Nothing to provision, but the files disappear when the pod restarts or is rescheduled, so every restart downloads the rates again (about 0.7 GB for two regions) and the panel shows the loading notices until it is done. |
| PersistentVolumeClaim | The files survive restarts, so the estimate is available at once after a restart. A `ReadWriteOnce` claim can be mounted on one node only, so it fits a single replica; with more replicas use a `ReadWriteMany` claim, or keep the `emptyDir`. |

Every controller replica serves the API, so every replica keeps its own copy and replicas do not coordinate. With the chart's default of 3 replicas on `emptyDir`, each replica downloads the data itself, three times the traffic above.

## Operations

### Is it working

1. Open a plan that has hibernated at least once. If the panel shows no loading or unavailable notice and its footer names a rate card date, the plan's region is priced.
2. Look at the controller logs. Downloads are logged by the `cost-rates` logger:

    | Message | Meaning |
    |---------|---------|
    | `rate slice updated` | A region was downloaded and is ready (`region`, `withSpot`). |
    | `rate download failed` | A download failed (`region`, `failures`, `retryIn`). |
    | `spot advisor download failed, building rates without spot discounts` | Spot discounts are missing from the data built in this round. |
    | `listing wanted rate regions failed, reusing the previous list` | The controller could not list plans or connectors. |

3. Check the metrics on the controller's metrics endpoint (see the [metrics reference](../reference/metrics.md) for the endpoint). Each replica reports its own.

    | Metric | Type | Labels | Meaning |
    |--------|------|--------|---------|
    | `hibernator_cost_rates_download_total` | counter | `region`, `result` (`success`, `failure` or `persist_failed`) | Region downloads, by outcome. `persist_failed` means the rates were fetched and are served from memory, but could not be written to the cache directory. |
    | `hibernator_cost_rates_download_bytes_total` | counter | none | Response bytes read from AWS, after decompression. It covers the price lists and the Spot Advisor file. |
    | `hibernator_cost_rates_last_success_timestamp_seconds` | gauge | `region` | Unix time of the last successful download of a region by this replica. It is not set for a region that was only loaded from a file, and it does not advance by itself because rates are not refreshed automatically. |
    | `hibernator_cost_rates_panics_total` | counter | `routine` | Panics recovered in the pricing path. The controller keeps running; any non-zero value is a bug to report. |

### Common situations

| What you see | Likely cause |
|--------------|--------------|
| Loading notice right after install or restart | The first download of a region takes a while. Watch `hibernator_cost_rates_download_bytes_total` grow. |
| `... is unavailable` notice | The download failed and no data exists for the region. Read the `rate download failed` log for the reason, typically blocked egress or an unreachable proxy. The retry happens on its own after `retryIn`. |
| A new region is not priced yet | The region list is re-evaluated every 5 minutes, then the download runs. |
| A region stays on old data | Rates are not refreshed automatically, see [Refreshing the rates](#refreshing-the-rates). If you deleted its file and it is still on old data, look for `rate download failed` on that region: the old data keeps being served while the download is retried. |

## Known Limitations

!!! warning "Pricing depends on the runtime download from AWS"
    Cost projection prices only from rates the controller downloads from AWS while it runs. If it cannot reach `pricing.us-east-1.amazonaws.com` and `spot-bid-advisor.s3.amazonaws.com`, the UI shows `Pricing data is unavailable. No estimate yet.` There is no offline mode and no way to seed the rates by hand. Only files that are already in the cost rates directory, for example on a persistent volume, keep being used. This is by design, because cost projection is a best-effort feature.

!!! note "Prices are frozen at download time"
    A region's prices are the ones AWS published when the region was downloaded. AWS publishes a new price-list version roughly monthly, and the controller does not look for it, so the prices drift until you [refresh the region](#refreshing-the-rates). Instance types AWS published after the download show as unmatched, and their units make a target **Partial**, until the region is refreshed. A region built while the Spot Advisor was unreachable has no Spot discounts until it is refreshed.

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
