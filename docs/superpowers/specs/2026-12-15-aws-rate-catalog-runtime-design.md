# AWS Rate Catalog — On-Demand, Per-Region, Runtime Download — Design

Status: **Draft, awaiting approval**
Date: 2026-12-15
Supersedes: sections 4 (Approaches) and 5.1–5.4 of `2026-12-15-aws-rate-card-generation-design.md`.
Keeps from it: goals G1, G3, G5 and the documentation goal G6 (section 5.5).
Builds on: `2026-12-11-cost-projection-design.md`, `2026-12-12-eks-karpenter-cost-projection-design.md`.

## 1. Intent and the change of direction

The first design generated a full 20-region rate card into the repository (`internal/cost/rates/aws.json`),
refreshed by a weekly PR. The requester rejected storing fetched AWS data in the repository and asked for:

> download on demand, only the regions referenced by the plans Hibernator manages, plus the fallback
> region `us-east-1`; store it on local disk relative to the controller; do not hold the information elsewhere.

Every rate must still come from an official AWS source and carry its provenance.
Measured for the example "only `ap-southeast-3`": that region's files are 145 MB (EC2) + 12 MB (RDS);
the `us-east-1` fallback is 485 MB (EC2) + 32 MB (RDS); the Spot Advisor file is 1.2 MB. Files are streamed,
never stored raw; only a small filtered result per region is kept. (Sizes from HTTP `Content-Length`, 2026-12-15.)

## 2. Goals, non-goals, anti-goals

**Goals**
- G1. No AWS price data is committed to the repository. The embedded `aws.json` and its `//go:embed` are removed.
- G2. The API server downloads, filters and caches rates for exactly: the regions resolved from managed
  HibernatePlans (via their CloudProvider / K8SCluster connectors) ∪ the default region (`us-east-1`).
- G3. Provenance per region (source URL pattern, price-list version, publication date, spot data date) is stored
  with the data and shown to users.
- G4. While a plan's region is not yet available, show `us-east-1` prices as a stopgap and tell the user plainly
  that the region's data is still loading (and which region is being shown). Before even `us-east-1` is
  available, show "pricing data loading" and no estimate.
- G5. Keep the exact per-variant rates and per-SKU spot discount model already built (Tasks 1–4).
- G6. User documentation for cost projection (concept page, executor sections), including the new requirements.

**Non-goals**
- Bundling any rates in the repo or the image. RI / Savings Plan / EDP; non-compute costs.
- Lazy download on the request path: a request never waits on a download.
- Pricing regions that no managed plan references (the region selector only offers loaded regions).
- **Offline / air-gapped operation (decision 2026-12-15).** Pricing depends solely on the runtime download. If the controller cannot fetch the data, cost projection shows "Pricing unavailable" — acceptable because the feature is best effort. There is no seeding tool and no supported way to pre-load the cache directory (see section 8, Known limitations).

**Anti-goals** (failure even if it technically works)
- A download that blocks API requests, exhausts memory, or serves a half-written/partial file.
- A restart loop or failing network that hammers AWS (backoff is mandatory).
- Silently showing fallback prices as if they were the plan's own region.

## 3. Constraints

- Official sources only: AWS Price List bulk files and the Spot Instance Advisor JSON (unchanged from the first design).
- The controller / API server needs outbound HTTPS to `pricing.us-east-1.amazonaws.com` and
  `spot-bid-advisor.s3.amazonaws.com` (standard `HTTP(S)_PROXY` environment honored). **This reverses the earlier
  non-goal "no runtime pricing lookups"**; runner pods remain offline and unchanged.
- `AGENTS.md`: no auto-commit; e2e tests not run automatically; Go binaries to `bin/`.
- Streaming parse only (never load a whole price-list file); bounded memory.
- Data directory is plain local disk; Kubernetes container disk is ephemeral, so persistence needs a volume.

## 4. Approaches

| # | Approach | Trade-off |
|---|---|---|
| 1 | **Background catalog inside the API server process** that derives wanted regions, downloads missing/stale regions one at a time (default region first), writes small per-region files, and feeds a new pricer | One process, no new workload; reuses `loadPlanConnectors`-style region resolution and the already-built parsers; needs egress from the controller pod |
| 2 | Separate CronJob filling a shared volume | Isolates network access, but needs a volume shared across pods and more moving parts |
| 3 | Lazy download on the first request for a region | Simplest, but the first user waits, and a download cannot sit on the request path |

**Chosen: 1** (the requester handed over the how; this is my pick).

## 5. Design

### 5.1 Components (package `internal/cost/catalog`, new)

- **Region demand.** `WantedRegions(ctx) []string`: resolves the region of every target of every HibernatePlan
  using the same rules as `Projector.resolveTargetRegion` (CloudProvider `spec.aws.region`; K8SCluster EKS region or
  its providerRef CloudProvider; otherwise the default region), plus the default region. Re-evaluated every 5 minutes
  and at startup (my call; no watch plumbing needed).
- **Downloader.** One worker, one download at a time. Order: default region first, then missing regions sorted,
  then stale regions. Per region: stream the EC2 and RDS price-list files into the existing parsers, plus the Spot
  Advisor file (fetched once per cycle, shared). Staleness uses the cheap per-offer `region_index.json` version check
  already implemented in the CLI (Task 5) and the spot `Last-Modified`; refresh cadence is daily (my call).
  Failures: exponential backoff 1 min → 1 h, keep the last good data, never delete a good slice on failure.
- **Store.** Directory `--cost-rates-dir` (default: a `cost-rates` directory next to the controller's working
  directory, as requested). One file per region: `aws/<region>.json` containing that region's EC2/RDS variant
  rates, spot discounts and source entries (`version`, `publishedAt`, URL template). Atomic temp-file + rename;
  a `region` slice above 2 MB is rejected. Loaded at startup, so a persisted volume makes restarts instant.
- **Pricer.** `CatalogPricer` implements `cost.Pricer`. `PriceUnit(unit, region)`: region loaded → exact region
  rate; region not loaded but default region loaded → default-region rate with `Source = default-region-fallback`
  and `DataStatus = loading` (or `unavailable` once downloads for that region have failed); nothing loaded →
  unmatched with `DataStatus = loading`. `SupportedRegions()` = loaded regions. Thread-safe swap on updates.
- **Surface.** `PlanProjection` gains `pricingData { status: ready|loading|unavailable, loadingRegions[],
  fallbackRegion, sources[] }`; the plan panel shows "Pricing data for ap-southeast-3 is still loading — showing
  us-east-1 prices" and the Status Board hint states the same. Fleet figures include a "partial" indicator while
  any plan is on a fallback.

### 5.2 Configuration and deployment

- Flags (API server): `--cost-rates-dir`, `--cost-rates-download` (default **true**; set false for
  air-gapped clusters that pre-seed the directory), existing `--cost-default-region`.
- Helm: `apiServer.costRates.download`, `apiServer.costRates.persistence` (default `emptyDir`, small size limit since
  only filtered slices are stored; optional PVC to survive restarts without re-downloading ≈ 0.7 GB for two regions).
- Metrics (project convention): `hibernator_cost_rates_download_total{region,result}`, bytes downloaded, and
  last-success timestamp per region; INFO logs for each download start/finish.
- No offline path: the earlier idea of repurposing the CLI (`hack/tools/gen-aws-rates`) as a seeding tool was dropped by
  the requester; the CLI and its Make target are removed. `--cost-rates-download=false` remains only as an off switch for clusters
  that block egress: nothing is fetched and, with an empty cache directory, regions are `unavailable`.

### 5.3 What happens to work already built

| Item | Fate |
|---|---|
| Task 1 pricer variants/spot/provenance, Task 2 API/UI spot flags | Kept; extended with `DataStatus` / `pricingData` |
| Task 3–4 parsers, `BuildCard`, `MarshalCard`, `Summarize` | Reused as the slice builder; whole-card assembly stays for the seed tool; per-region slice output added |
| Task 5 `gen-aws-rates` CLI + Make target | Was repurposed as a seeding tool (built and reviewed), then REMOVED by the requester's decision of 2026-12-15 (see section 8); the shared `catalog.SliceStale` helper stays |
| Task 7 weekly refresh workflow | Removed (nothing in the repo to refresh) |
| Task 6 (generate + commit full card), Task 9 (generated rate-card reference page) | Dropped |
| Embedded `aws.json`, `NewEmbeddedAWSPricer`, `//go:embed` | Removed; tests move to small fixture-built pricers |

### 5.4 Documentation (G6)

Concept page `website/docs/concepts/cost-projection.md`, executor-guide sections, `web-ui.md` link and nav
(as in the first design), plus: network egress and disk requirements, loading/fallback behavior, air-gapped seeding,
Helm values, and the limitations list (RI/Savings Plans, Spot Advisor staleness, unmapped RDS engines
`oracle-ee` / `custom-*`, bare-metal `*.metal` types, EC2 executor not capturing spot lifecycle).

## 6. Testing

- Downloader: httptest servers with the existing trimmed fixtures; backoff, atomic write, resume-after-failure, never
  deleting good data; no real network in any test.
- Catalog + pricer: fixture slices; loaded / fallback-loading / unavailable / nothing-loaded states; concurrent
  reads during swap (race detector).
- Region demand: plans with CloudProvider-only, K8SCluster-with-providerRef, no region (default), duplicates.
- API/UI: `pricingData` states render the loading notice; existing spot-flag tests unchanged.
- E2E suite untouched.

## 7. Left to the builder

Slice file schema details; exact refresh cadence constants; where in `internal/api/server` the catalog is started
and stopped; Helm values naming; metric label sets; how the dev-ui demo gets sample rates (see below).

## 8. Open items and known limitations

- **Dev-UI demo.** `hack/dev-ui/demo` currently relies on the embedded card. Without data it would show "loading"
  forever when offline. Proposal: demo mode ships a tiny fixture slice clearly labelled demo data (needs the
  requester's OK because it is hand-made data, not AWS data).
- **Region selector.** Only loaded regions are offered (consequence of the non-goal above).
- **Known limitation — egress required.** Pricing depends solely on the runtime download from AWS. A cluster without outbound HTTPS to `pricing.us-east-1.amazonaws.com` and `spot-bid-advisor.s3.amazonaws.com` sees "Pricing unavailable"; there is no offline seeding path. (A cache directory that already holds slices, for example on a persistent volume, keeps serving them.)
- **First-start latency.** About 517 MB must stream before any estimate appears (not yet measured end to end).
- Spot Advisor data may be stale (accepted earlier); the data date is shown with the estimate.
