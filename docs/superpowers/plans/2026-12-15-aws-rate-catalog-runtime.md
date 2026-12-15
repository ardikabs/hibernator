# AWS Rate Catalog (On-Demand, Per-Region) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the embedded, committed AWS rate card with a catalog that downloads official AWS rates on demand, only for regions referenced by managed HibernatePlans plus the default region, caches them on local disk, and tells users while a region is still loading.

**Architecture:** A new package `internal/cost/catalog` holds a fetcher (extracted from the Task 5 CLI), an on-disk per-region store, a thread-safe `Catalog` that implements `cost.Pricer`, and a background `Runner` (manager runnable) that derives wanted regions from plans/connectors and downloads one region at a time. The API/UI surface a `pricingData` status. The existing CLI becomes an offline seeding tool.

**Tech Stack:** Go 1.26, controller-runtime (manager runnable), `internal/cost/ratesgen` parsers (already built), OpenAPI codegen, Next.js UI, Helm.

**Spec:** `docs/superpowers/specs/2026-12-15-aws-rate-catalog-runtime-design.md` (supersedes the generation design's approaches; the old plan `2026-12-15-aws-rate-card-generation.md` Tasks 1–5 and 7 are already done and reused, its Tasks 6, 8 and 9 are replaced by this plan).

## Global Constraints

- **Never commit.** `AGENTS.md`: "NEVER auto-commit". Leave all changes in the working tree; reviewers diff the working tree.
- **Never run `test/e2e/...`.** Unit tests only; target packages (`go test ./internal/cost/...`).
- Go binaries go to `bin/`; new Go files carry the 3-line Apache header used by `internal/cost/pricer.go`; comments explain WHY, not WHAT.
- Official sources only: AWS Price List bulk files and the Spot Instance Advisor JSON; no AWS price data is committed, embedded or hand-typed anywhere (the only exception, test fixtures under `testdata/`, are trimmed copies of real rows).
- No real network in any `_test.go`; tests use `httptest`.
- Streaming parse only; a request never waits on a download; downloads run one at a time with exponential backoff 1 min → 1 h; a failed refresh never deletes or replaces good data.
- Per-region slice budget: ≤ 2 MB (2097152 bytes); retention guard 0.9 vs the previous slice for that region.
- Wanted regions = regions resolved from managed HibernatePlans (CloudProvider `spec.aws.region`; K8SCluster EKS region or providerRef CloudProvider region; otherwise default) ∪ default region `us-east-1`. Region demand re-evaluated every 5 minutes and at startup; refresh check daily.
- Region strings come from user-controlled CRD fields: they must match `^[a-z]{2}(-[a-z]+)+-[0-9]+$` before use in a URL or file path.
- Flags (API server): `--cost-rates-dir` (default: `cost-rates` directory next to the controller binary), `--cost-rates-download` (default `true`), existing `--cost-default-region`.
- Runner pods remain offline and unchanged.

## Review Focus

1. **Path traversal / SSRF through the region string** (`../x`, `us-east-1/../../etc`, uppercase, empty, over-long) must be rejected everywhere it reaches a URL or path. (Tasks 2, 4)
2. **Download hangs, huge files or shutdown mid-download** must not block API requests, exhaust memory, or leave a partial file. (Tasks 1, 4)
3. **A failed or shrunken refresh must not destroy good data**; a corrupt file on disk at startup must be skipped, not crash the controller. (Tasks 2, 4)
4. **Concurrent reads during a slice swap** never see mixed state (race detector). (Task 3)
5. **Fallback honesty:** a region on fallback or still loading is never shown as exact; the fleet total is marked partial; with `--cost-rates-download=false` and an empty directory the status is `unavailable`, not an endless "loading". (Tasks 3, 4, 6)

---

### Task 1: Extract the fetch layer into `internal/cost/catalog`

**Files:**
- Create: `internal/cost/catalog/fetch.go`, `internal/cost/catalog/engines.go`, `internal/cost/catalog/fetch_test.go`
- Modify: `hack/tools/gen-aws-rates/main.go`, `hack/tools/gen-aws-rates/main_test.go` (use the new package; behaviour unchanged)

**Interfaces:**
- Consumes: `ratesgen.ParseEC2PriceList/ParseRDSPriceList/ParseSpotAdvisor`, `ratesgen.EngineMapping`, `cost.SourceEntry`.
- Produces:
  - `type RegionData struct{ Region string; EC2, RDS ratesgen.VariantRates; Sources []cost.SourceEntry }` (Sources: EC2 and RDS entries, URL = `<base>/offers/v1.0/aws/<Offer>/current/<region>/index.json`).
  - `type Fetcher struct{ BaseURL, SpotURL string; Client *http.Client; MaxRetries int; RetryDelay time.Duration }`, `func NewFetcher() *Fetcher` (production defaults: base `https://pricing.us-east-1.amazonaws.com`, spot `https://spot-bid-advisor.s3.amazonaws.com/spot-advisor-data.json`, 30 min per-request timeout, 3 retries, honors `HTTP(S)_PROXY`).
  - `func (f *Fetcher) FetchRegion(ctx context.Context, region string, engines []ratesgen.EngineMapping) (RegionData, error)`
  - `func (f *Fetcher) FetchSpot(ctx context.Context) (ratesgen.SpotAdvisor, cost.SourceEntry, error)`
  - `func (f *Fetcher) RemoteVersions(ctx context.Context, region string) (ec2, rds string, err error)` (the cheap `region_index.json` signal from Task 5)
  - `func (f *Fetcher) SpotLastModified(ctx context.Context) (time.Time, error)`
  - `func ValidRegion(region string) bool` (the regex in Global Constraints); every Fetcher method returns an error for an invalid region before any request.
  - `func DefaultRDSEngines() []ratesgen.EngineMapping` — the mapping currently in `hack/tools/gen-aws-rates/config.json` (mysql, postgres, mariadb, aurora-mysql, aurora-postgresql, sqlserver-ex/web/se/ee, oracle-se2), moved to Go code; `oracle-ee` and `custom-*` stay unmapped.

- [ ] **Step 1: Write failing tests** in `fetch_test.go` with an `httptest` server and the existing `ratesgen/testdata` fixtures: `TestFetchRegion_ReturnsParsedRatesAndSources` (URL placeholder replaced by the concrete region URL), `TestFetchRegion_RejectsInvalidRegion` (table: `""`, `"../x"`, `"us-east-1/.."`, `"US-EAST-1"`, 40-char string; asserts no request reached the server), `TestFetch_RetriesOn5xxNotOn404`, `TestFetch_TruncatedBodyErrors`, `TestRemoteVersions_FromRegionIndex`, `TestSpotLastModified_MissingHeaderErrors`, `TestDefaultRDSEngines_ExcludesOracleEE`.
- [ ] **Step 2: Run** `go test ./internal/cost/catalog/ -v` → FAIL (package missing).
- [ ] **Step 3: Implement** by moving the fetch/retry/`trackedReader`/region-index logic out of `hack/tools/gen-aws-rates/main.go` into the new package (do not rewrite it; keep its behaviour and tests), then switch `main.go` to call `catalog.Fetcher` and delete the moved code. The CLI's own tests must still pass unchanged apart from import/plumbing edits.
- [ ] **Step 4: Run** `go test ./internal/cost/... ./hack/tools/gen-aws-rates/ -v`, `go vet ./internal/cost/... ./hack/...`, `gofmt -l internal hack` → PASS / clean.

### Task 2: Per-region store, slice builder, merge

**Files:**
- Create: `internal/cost/catalog/store.go`, `internal/cost/catalog/slice.go`, `internal/cost/catalog/store_test.go`, `internal/cost/catalog/slice_test.go`

**Interfaces:**
- Consumes: Task 1 `RegionData`, `ValidRegion`; `ratesgen.BuildCard`, `ratesgen.MarshalCard`, `cost.RateCard`.
- Produces:
  - `type Store struct{ Dir string }`; `func (s Store) Save(region string, slice cost.RateCard) error` (atomic temp+rename, file `<Dir>/aws/<region>.json`, creates dirs, rejects invalid region and slices whose only region differs); `func (s Store) Load(region string) (cost.RateCard, bool, error)`; `func (s Store) Regions() ([]string, error)`.
  - `func BuildSlice(region string, data RegionData, spot ratesgen.SpotAdvisor, spotSource cost.SourceEntry, previous *cost.RateCard) (cost.RateCard, error)` — calls `ratesgen.BuildCard` with `Config{Regions: []string{region}, DefaultRegion: region, MinSKURetention: 0.9, MaxBytes: 2097152, RDSEngines: DefaultRDSEngines()}`; fails on an empty EC2 or RDS set.
  - `func MergeSlices(slices map[string]cost.RateCard, defaultRegion string) (cost.RateCard, error)` — union of `Variants`/`SpotDiscountPct` by region, `Source.Entries` union sorted by Offer then URL, `Version` = newest date, `DefaultRegion` = `defaultRegion`; error if `defaultRegion` is absent.

- [ ] **Step 1: Write failing tests:** `TestStore_SaveLoadRoundTrip` (DeepEqual), `TestStore_RejectsInvalidRegion` (no file created outside Dir; table as in Task 1), `TestStore_SaveIsAtomic` (a failing marshal leaves the previous file untouched), `TestStore_LoadCorruptFileReturnsErrorNotPanic`, `TestBuildSlice_OnlyRequestedRegion`, `TestBuildSlice_RetentionGuardAgainstPrevious`, `TestMergeSlices_UnionAndDefault`, `TestMergeSlices_MissingDefaultErrors`, `TestMergedCardLoadsIntoStaticPricer` (merged card through `cost.NewStaticPricer` prices a unit in each region exactly).
- [ ] **Step 2: Run** `go test ./internal/cost/catalog/ -run 'Store|Slice|Merge' -v` → FAIL.
- [ ] **Step 3: Implement** the signatures above (slice files are `cost.RateCard` JSON written by `ratesgen.MarshalCard`).
- [ ] **Step 4: Run** `go test ./internal/cost/... -v`, `go vet`, `gofmt` → PASS.

### Task 3: `Catalog` pricer with loading/unavailable status

**Files:**
- Modify: `internal/cost/pricer.go` (add `PriceResult.RegionDataStatus string`)
- Create: `internal/cost/catalog/catalog.go`, `internal/cost/catalog/catalog_test.go`

**Interfaces:**
- Consumes: Task 2 `MergeSlices`; `cost.NewStaticPricer`; `cost.Pricer` interface.
- Produces:
  - `type RegionStatus string` with consts `StatusReady="ready"`, `StatusLoading="loading"`, `StatusUnavailable="unavailable"`.
  - `func NewCatalog(defaultRegion string) *Catalog`; `func (c *Catalog) SetSlice(region string, slice cost.RateCard) error` (rebuilds the merged `StaticPricer` and swaps it atomically; marks the region ready); `func (c *Catalog) SetStatus(region string, s RegionStatus)`; `func (c *Catalog) Status(region string) RegionStatus`; `func (c *Catalog) Snapshot() []cost.SourceEntry`.
  - `*Catalog` implements `cost.Pricer` (`PriceUnit`, `SupportedRegions` = ready regions, `DefaultRegion`, `Currency` "USD", `RateCardVersion` = merged version or ""). `PriceResult.RegionDataStatus` is `""` when the requested region is ready; `"loading"` or `"unavailable"` (from `Status(region)`; unknown region → `"loading"`) when the unit fell back to the default region; when the default region itself is not ready the result is `Matched=false` with the default region's status.

- [ ] **Step 1: Write failing tests:** `TestCatalog_NothingLoadedReportsLoading`, `TestCatalog_FallbackToDefaultFlagsLoading`, `TestCatalog_FallbackFlagsUnavailableAfterSetStatus`, `TestCatalog_ReadyRegionIsExact` (`RegionDataStatus==""`, source exact-region), `TestCatalog_SupportedRegionsOnlyReady`, `TestCatalog_ConcurrentReadsDuringSwap` (goroutines pricing while `SetSlice` runs; run with `-race`).
- [ ] **Step 2: Run** `go test ./internal/cost/catalog/ -run Catalog -race -v` → FAIL.
- [ ] **Step 3: Implement** with a `sync.RWMutex` around the current pricer pointer and the status map; build the new merged pricer outside the lock, then swap.
- [ ] **Step 4: Run** `go test ./internal/cost/... -race -v`, `go vet`, `gofmt` → PASS.

### Task 4: Region demand and background runner

**Files:**
- Modify: `internal/cost/projector.go` (extract `func ResolveRegion(planNamespace string, target hibernatorv1alpha1.Target, connectors ConnectorLookup, regionOverride, defaultRegion string) string` from `resolveTargetRegion`; the method calls it), `internal/metrics/metrics.go` (three metrics)
- Create: `internal/cost/catalog/runner.go`, `internal/cost/catalog/runner_test.go`, `internal/api/server/cost_regions.go`, `internal/api/server/cost_regions_test.go`

**Interfaces:**
- Consumes: Tasks 1–3; `cost.ConnectorLookup`; controller-runtime `client.Reader`.
- Produces:
  - `type RegionSource interface{ WantedRegions(ctx context.Context) ([]string, error) }` (catalog package).
  - `func NewPlanRegionSource(c client.Reader, defaultRegion string) catalog.RegionSource` in `internal/api/server/cost_regions.go`: lists HibernatePlans (all namespaces), CloudProviders and K8SClusters once, resolves every target with `cost.ResolveRegion`, drops invalid regions, always includes `defaultRegion`, sorted unique.
  - `type Runner struct{ Catalog *Catalog; Store Store; Fetcher *Fetcher; Regions RegionSource; DefaultRegion string; Download bool; Log logr.Logger; Clock clock.Clock; DemandInterval, RefreshInterval, MinBackoff, MaxBackoff time.Duration }` with `Start(ctx context.Context) error` (blocks until ctx done), `NeedLeaderElection() bool { return false }`, and an unexported `syncOnce(ctx)` driven by tests.
  - Metrics: `CostRatesDownloadTotal{region,result}` counter, `CostRatesDownloadBytes` counter, `CostRatesLastSuccessTimestamp{region}` gauge (names prefixed `hibernator_cost_rates_`).
- Behaviour: at start, load every `Store` slice into the `Catalog` (a corrupt file is logged and skipped; region stays `loading`); each pass computes wanted regions, marks missing ones `loading`, downloads default region first then the rest sorted, one at a time, saving each slice before moving on; a region whose latest remote version equals its stored source versions is skipped; on failure keep old data, mark `unavailable` only if there is no data for that region and downloads have failed, retry with exponential backoff; when `Download` is false nothing is fetched and a region without stored data is marked `unavailable`; a cancelled ctx aborts mid-download leaving no partial file.

- [ ] **Step 1: Write failing tests:** `TestResolveRegion_PrecedenceMatchesProjector` (existing projector region tests still pass), `TestPlanRegionSource_ResolvesConnectorsAndAddsDefault`, `TestPlanRegionSource_DropsInvalidRegions` (`../x` in a CloudProvider), `TestRunner_DefaultRegionDownloadedFirst`, `TestRunner_SkipsUpToDateRegion`, `TestRunner_FailureKeepsOldDataAndBacksOff` (fake clock; asserts backoff doubling, cap, data intact), `TestRunner_CorruptSliceOnDiskIsSkipped`, `TestRunner_DownloadDisabledEmptyDirIsUnavailable`, `TestRunner_CancelMidDownloadLeavesNoPartialFile`, `TestRunner_NewRegionAppearsOnNextPass`.
- [ ] **Step 2: Run** `go test ./internal/cost/... ./internal/api/server/ -run 'Runner|ResolveRegion|PlanRegionSource' -race -v` → FAIL.
- [ ] **Step 3: Implement** the signatures and behaviour above; the runner uses one goroutine and only the existing parsers (streaming).
- [ ] **Step 4: Run** `go test ./internal/cost/... ./internal/api/server/ -race`, `go vet`, `gofmt` → PASS.

### Task 5: Wire into the API server, flags, and remove the embedded card

**Files:**
- Modify: `internal/api/server/server.go` (new `Config.CostPricer cost.Pricer`; when `CostProjector` is nil build it from `CostPricer`, or from an empty `catalog.NewCatalog(cfg.CostDefaultRegion)` if nil), `cmd/controller/app/app.go` (flags, runner registration via `mgr.Add`), `internal/cost/pricer.go` (remove `NewEmbeddedAWSPricer`, `embeddedAWSRatesJSON`, `//go:embed`), tests that used the embedded card: `internal/cost/pricer_test.go`, `internal/cost/projector_test.go`, `internal/api/server/*_test.go`, `ui`/demo files if they reference rates
- Delete: `internal/cost/rates/aws.json` (and the empty `rates/` directory)

**Interfaces:**
- Consumes: Tasks 3–4. Produces: flags `--cost-rates-dir string` (env `COST_RATES_DIR`; default `<dir of os.Executable()>/cost-rates`), `--cost-rates-download bool` (env `COST_RATES_DOWNLOAD`, default `true`); in `app.go` a function that builds `Store`, `Fetcher`, `Catalog`, `Runner` (with `NewPlanRegionSource(mgr.GetClient(), opts.CostDefaultRegion)`), registers the runner, and passes the `Catalog` as `server.Config.CostPricer`.
- Test helper (new, in `internal/cost/costtest`): `func FixturePricer(t testing.TB, regions ...string) cost.Pricer` returning a `catalog.Catalog` loaded from small slices built from the `ratesgen/testdata` fixtures, so tests that used the embedded card keep exact, deterministic prices.

- [ ] **Step 1: Write failing tests:** `TestApp_CostRatesFlagsDefaults` (flag parsing: dir default ends in `cost-rates`, download default true), `TestServerNew_WithoutPricerStartsLoading` (cost projection of a plan with restore data returns `Matched=false`/loading, no panic), plus run the existing suites to find every test that referenced `NewEmbeddedAWSPricer` or embedded-card prices.
- [ ] **Step 2: Run** `go build ./... && go test ./internal/cost/... ./internal/api/... ./cmd/... 2>&1 | tail -40` → FAIL/compile errors as expected after the removal is started.
- [ ] **Step 3: Implement:** remove the embedded card; migrate each affected test to `costtest.FixturePricer` and re-derive expected numbers from the fixture rates (never weaken assertions); add flags and wiring; keep `--cost-default-region`.
- [ ] **Step 4: Run** `go build ./... && go test ./internal/cost/... ./internal/api/... ./cmd/... -race`, `go vet ./...`, `gofmt -l .` (ignore pre-existing unrelated files) → PASS. Confirm `git status` shows `internal/cost/rates/aws.json` deleted and no other deletions.

### Task 6: `pricingData` in the projection, API and UI

**Files:**
- Modify: `internal/cost/projector.go` (`PlanProjection.PricingData`, fleet partial flag), `internal/api/server/cost.go`, `internal/api/server/status_board.go` (fleet), `api/openapi/v1/openapi.yaml`, regenerated `internal/api/v1/gen.go` and `ui/src/lib/api/schema.d.ts`, `ui/src/components/cost-projection-panel.tsx`, `ui/src/lib/views/cost.ts`, `ui/src/app/(dashboard)/page.tsx`
- Test: `internal/cost/projector_test.go`, `internal/api/server/cost_test.go`, UI tests next to each changed UI file

**Interfaces:**
- Consumes: Task 3 `PriceResult.RegionDataStatus`.
- Produces: `type PricingData struct{ Status string /*ready|loading|unavailable*/; LoadingRegions, UnavailableRegions []string; FallbackRegion string }` on `PlanProjection` (`json:"pricingData"`); `FleetSummary.PricingPartial bool` (`json:"pricingPartial,omitempty"`); OpenAPI `PricingData` schema and the two fields; panel notice text exactly `Pricing data for <region[, region]> is still loading — showing <fallback> prices.` (loading) and `Pricing data for <regions> is unavailable — showing <fallback> prices.` (unavailable); when nothing is priced yet the panel says `Pricing data is loading. No estimate yet.`; Status Board hint gains the sentence `Some plans use fallback region prices while their region data loads.` only when `pricingPartial` is true.
- Aggregation rule: `Status` = `unavailable` if any priced unit reported it, else `loading` if any reported loading, else `ready`; the region lists come from the targets' REQUESTED regions (`TargetProjection.Region`) whose units reported that status, never from a unit's resolved region (on fallback that is the default region and would name the wrong region); `FallbackRegion` is the `PriceResult.FallbackRegion` of those units.

- [ ] **Step 1: Write failing tests:** projector table test over a fake `Pricer` returning each `RegionDataStatus` (assert `PricingData` and that totals still use fallback rates); API mapping test; UI tests rendering the three notices and asserting no "estimate" figure is shown in the nothing-loaded case.
- [ ] **Step 2: Run** `go test ./internal/cost/ ./internal/api/server/ -run 'Pricing' -v` and `cd ui && npx vitest run <changed test files>` → FAIL.
- [ ] **Step 3: Implement**; run `make generate-openapi` and `cd ui && npm run generate:api` (if a generator needs a tool that cannot be obtained, report BLOCKED with the error, do not hand-edit generated files).
- [ ] **Step 4: Run** the Step 2 commands plus `go build ./...`, `cd ui && npx tsc --noEmit` → PASS.

### Task 7: Repurpose the CLI as an offline seeding tool; remove generation leftovers

**Files:**
- Modify: `hack/tools/gen-aws-rates/main.go`, `hack/tools/gen-aws-rates/main_test.go`, `Makefile`
- Delete: `hack/tools/gen-aws-rates/config.json`, `.github/workflows/cost-rates-refresh.yaml`; remove `Summarize` and its tests from `internal/cost/ratesgen/build.go`/`build_test.go` if nothing else uses it (grep first)

**Interfaces:**
- Consumes: Tasks 1–2. Produces: CLI flags `-regions` (comma list; default `us-east-1`), `-out-dir` (default `cost-rates`), `-force`, `-base-url`, `-spot-url`; writes one slice per region through `catalog.Store` (same files the runner reads); Make target `seed-cost-rates REGIONS=ap-southeast-3 OUT_DIR=<dir>` (not a prerequisite of `generate`; the old `generate-cost-rates` target is removed).

- [ ] **Step 1: Write failing tests** (httptest): `TestRun_SeedsRequestedRegionsAndDefaultOnly`, `TestRun_SkipsUpToDateUnlessForce`, `TestRun_InvalidRegionRejectedBeforeAnyRequest`, `TestRun_FailureLeavesExistingSlicesUntouched`.
- [ ] **Step 2: Run** `go test ./hack/tools/gen-aws-rates/ -v` → FAIL.
- [ ] **Step 3: Implement**; delete the listed files; `grep -rn "generate-cost-rates\|cost-rates-refresh\|rates/aws.json" .` must return only historical docs/specs/plans.
- [ ] **Step 4: Run** `go test ./hack/... ./internal/cost/... -v`, `go vet`, `gofmt`, `make -n seed-cost-rates REGIONS=ap-southeast-3` → PASS.

### Task 8: Helm chart

**Files:**
- Modify: `charts/hibernator/values.yaml`, `charts/hibernator/templates/deployment.yaml`, regenerated `charts/hibernator/README.md` (via `make generate`'s helm-docs step or `helm-docs` directly; only if the generator is available)

**Interfaces:** values `apiServer.costRates.download` (default `true`), `apiServer.costRates.dir` (default `/var/cache/hibernator/cost-rates`), `apiServer.costRates.emptyDirSizeLimit` (default `256Mi`), `apiServer.costRates.persistence.existingClaim` (default `""`, when set the claim replaces the emptyDir; documented as single-replica only because of RWO). Under `apiServer.enabled`, the deployment passes `--cost-rates-dir` and `--cost-rates-download=<bool>` and mounts a `cost-rates` volume at `dir`.

- [ ] **Step 1: Verify first** with `helm template` that today's chart renders (`helm template x charts/hibernator --set apiServer.enabled=true ...` — see `charts/hibernator/ci` or existing values for required settings); then add the values and template blocks with doc comments in the existing `# apiServer.… --` style.
- [ ] **Step 2: Verify** `helm template` output contains the flags, volume and mount for default values, for `existingClaim=foo`, and for `download=false`; and renders nothing new when `apiServer.enabled=false`. If `helm` is unavailable, say so and state exactly what was not verified.

### Task 9: User documentation

**Files:**
- Create: `website/docs/concepts/cost-projection.md`
- Modify: `website/docs/user-guides/ec2-executor.md`, `eks-executor.md`, `karpenter-executor.md`, `rds-executor.md`, `noop-executor.md`, `workloadscaler-executor.md`, `web-ui.md`, `website/mkdocs.yml`

- [ ] **Step 1: Write the concept page** with sections: What it estimates; Algorithm (region resolution order, unit extraction, pricing precedence incl. variants and spot, off-hours × 30/7, current-cycle progress); Data sources (AWS Price List + Spot Instance Advisor downloaded on demand for only the regions your plans use plus `us-east-1`; restore ConfigMap; connectors; schedule); Loading and fallback behaviour (what users see); Requirements (outbound HTTPS to `pricing.us-east-1.amazonaws.com` and `spot-bid-advisor.s3.amazonaws.com`, proxy variables, disk, flags and Helm values, persistence trade-off, air-gapped seeding with `make seed-cost-rates`); Limitations (RI/Savings Plans, Spot Advisor is an undocumented rolling average that may lag — the data date is shown, EC2 executor does not capture spot lifecycle, RDS engines not priced: Oracle Enterprise (BYOL only) and `custom-*`, SQL Server rows with licenseModel NA, bare-metal `*.metal` types, exceptions ignored in fleet figure, transitions not subtracted).
- [ ] **Step 2: Add a "Cost projection" section** to each executor guide (what is captured, what is not, link to the concept page); NoOp and WorkloadScaler: one sentence on being non-estimable. Add one sentence and link in `web-ui.md`; add `Cost Projection: concepts/cost-projection.md` under Concepts in `mkdocs.yml`.
- [ ] **Step 3: Verify** `make docs-build` (requires Docker; if unavailable say so and check every link and nav path by hand) → no missing-page warnings.

### Task 10: Final verification

- [ ] **Step 1:** `go build ./... && go vet ./... && gofmt -l internal hack cmd` (report pre-existing noise separately), `go test ./internal/... ./cmd/... ./hack/... ./pkg/... -race 2>&1 | tail -30`, `cd ui && npx tsc --noEmit && npm test -- --run`.
- [ ] **Step 2:** `make generate` is not run (it rewrites unrelated files); instead run `make generate-openapi` and `make generate-executor-schemas` and confirm `git status --porcelain internal/api/v1 ui/src/lib/api pkg/executorparams/schemas` shows only the Task 6 changes.
- [ ] **Step 3:** `grep -rn "NewEmbeddedAWSPricer\|go:embed rates\|rates/aws.json" --include=*.go --include=*.md --include=Makefile --include=*.yaml .` returns only historical specs/plans. Report every check not run.

---

## Self-review notes

- **Spec coverage:** G1 (no data in repo) → Tasks 5, 7; G2 (demand regions + default, on-demand download) → Tasks 1, 4; G3 (provenance shown) → Tasks 2, 6, 9; G4 (stopgap + loading notice) → Tasks 3, 6; G5 (exact model) → reuse of Tasks 1–4 of the old plan; G6 (docs) → Task 9; config/Helm/metrics (§5.2) → Tasks 4, 5, 8; air-gapped seeding → Task 7; region validation (new constraint) → Tasks 1, 2, 4.
- **Not covered, by spec:** demo fixture data for `hack/dev-ui` (left to the requester; follow-up issue), lazy download, unloaded-region selection, RI/Savings Plans, EC2 spot lifecycle.
- **Type consistency:** `RegionData`, `ValidRegion`, `Store`, `BuildSlice`, `MergeSlices` (Tasks 1–2) feed `Catalog` (3) and `Runner` (4); `PriceResult.RegionDataStatus` (3) feeds `PricingData` (6); `costtest.FixturePricer` (5) uses `catalog.Catalog` (3).

---

## Amendment (2026-12-15, requester decision after Task 7 was reviewed): no offline path

The requester decided that pricing depends **solely on the runtime download**; if the controller cannot fetch rates it shows "Pricing unavailable" (best effort). Consequences for the remaining work:

- **Task 7b (new, replaces the seeding tool):** delete `hack/tools/gen-aws-rates/` entirely, the Makefile target `seed-cost-rates`, and everything only they used; keep `catalog.SliceStale` (used by the Runner); sweep the cleanup list (dead `Fetcher.NewestRemoteVersions` + test, stale comments in `ratesgen/build.go` `Config.MaxBytes`, `catalog/fetch.go:8`, `catalog/slice.go:28`). `--cost-rates-download` stays as a plain off switch.
- **Task 8:** the `apiServer.costRates.download` doc comment must say "set to false to stop all downloads (for clusters that block egress); cost projection then shows Pricing unavailable unless the directory already holds data" — NOT "air-gapped clusters that pre-seed".
- **Task 9 (docs):** replace the "air-gapped seeding with `make seed-cost-rates`" requirement with a **Known limitations** entry: pricing depends solely on the runtime download from AWS (outbound HTTPS to `pricing.us-east-1.amazonaws.com` and `spot-bid-advisor.s3.amazonaws.com`, proxy via `extraEnv`); without it the UI shows "Pricing unavailable"; there is no offline seeding path.
- **Task 10:** the leftover grep also covers `gen-aws-rates` and `seed-cost-rates` (live references must be gone outside historical docs/specs/plans).
