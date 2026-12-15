# AWS Rate Card Generation & Cost Projection Docs Implementation Plan
> **Superseded in part (2026-12-15):** Tasks 6, 8 and 9 were replaced by `2026-12-15-aws-rate-catalog-runtime.md` after the requester rejected committing generated AWS data. Tasks 1-5 and 7 were completed and are reused (Task 7 is removed again by the new plan).

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make every number in `internal/cost/rates/aws.json` come from official AWS data via a deterministic generator, refresh it on a schedule, and document cost projection for users.

**Architecture:** A parsing/assembly package `internal/cost/ratesgen` (testable, no network) is driven by a thin CLI `hack/tools/gen-aws-rates`. The card schema gains exact per-variant rates and per-SKU spot discounts; `StaticPricer` prefers them. A weekly workflow regenerates the card and opens a PR; hermetic tests guard the committed card.

**Tech Stack:** Go 1.26 (stdlib `encoding/json` streaming), testify, GitHub Actions, MkDocs, Next.js UI (`ui/`), OpenAPI codegen.

**Spec:** `docs/superpowers/specs/2026-12-15-aws-rate-card-generation-design.md`

## Global Constraints

- **Never commit.** `AGENTS.md`: "NEVER auto-commit". Leave all changes in the working tree; reviewers diff the working tree. Plan steps therefore have no commit step.
- **Never run `test/e2e/...`.** Unit tests only.
- Go binaries go to `bin/` (`go build -o bin/{name}`); `go run ./hack/tools/...` is the existing pattern for generators.
- No network in any `_test.go`, in `make generate`, in `make build`, or in `.github/workflows/docs.yml`. Only `make generate-cost-rates` and the refresh workflow touch the network.
- Official sources only. EC2 `https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonEC2/current/<region>/index.json`; RDS `.../AmazonRDS/current/<region>/index.json`; spot `https://spot-bid-advisor.s3.amazonaws.com/spot-advisor-data.json`; version check `https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/index.json`.
- EC2 row filter: tenancy `Shared`, `preInstalledSw` `NA`, `capacitystatus` `Used`, `operation` `RunInstances`, OS `Linux` or `Windows`.
- Embedded card size budget: **≤ 2 MB** (2097152 bytes); generator errors above it.
- Guard: generator fails (writes nothing) if the new card has **> 10%** fewer SKUs than the previous card for any service, a region is missing, or a required price-list attribute is absent.
- Output is deterministic: sorted keys, fixed precision (4 decimals for rates), no timestamps except source dates.
- Missing-data rule: no official on-demand rate → `Matched=false`. Spot unit with no advisor entry → priced on-demand and flagged `SpotUnavailable`.
- JSON card changes are additive; legacy cards (no `variants`) price exactly as before; `MergeOverlay` keeps working for legacy fields.
- Region set = the 20 regions currently in the card's `regionMultipliers`; default region `us-east-1`.
- File header for new Go files: the 3-line Apache boilerplate used by `internal/cost/pricer.go`.
- Code comments explain WHY, not WHAT (project convention). Tests target specific packages (`go test ./internal/cost/...`), never `test/e2e/...`.
- Spot data staleness is accepted (requester decision): no age guard. The card records the Spot Advisor file's exact `Last-Modified` date in `source.entries[].publishedAt`; docs and the generated reference show that date.

## Review Focus

1. **Wrong price row picked.** The EC2 file holds several rows per SKU (dedicated hosts, reservations, other usage types); the parser must pick only the filtered row, fail on two conflicting rates for the same key, and ignore zero-priced rows. (Task 3)
2. **Wrong RDS license model / engine.** SQL Server and Oracle have "License included" and "Bring your own license" rows; an unmapped API engine (e.g. `custom-oracle-ee`) must be unmatched, never silently priced as MySQL. (Task 3)
3. **Partial or corrupt download writes a bad card.** HTTP 404, truncated JSON, or an empty region must abort with a non-zero exit and leave `aws.json` untouched (atomic write). (Task 5)
4. **Spot Advisor oddities.** Missing OS block, instance type absent, percentage outside 0–100, or format change must not produce a negative or zero rate; unknown shape fails loudly. (Task 4)
5. **Legacy cards and overlays.** A card without `variants`, and `MergeOverlay` on a new card, must not panic or double-apply multipliers. (Task 1)

---

### Task 1: Pricer — variant rates, spot discount, provenance

**Files:**
- Modify: `internal/cost/pricer.go`
- Test: `internal/cost/pricer_test.go`

**Interfaces:**
- Produces (new fields on existing types, all JSON-additive):
  - `RateCard.Source *RateCardSource` (`json:"source,omitempty"`); `type RateCardSource struct{ Entries []SourceEntry }`; `type SourceEntry struct{ Offer, URL, Version, PublishedAt string }` (json: `offer,url,version,publishedAt`).
  - `ServiceRates.VariantDimensions []string` (`variantDimensions`), `ServiceRates.VariantDefaults map[string]string` (`variantDefaults`), `ServiceRates.Variants map[string]map[string]map[string]float64` (`variants`, indexed `[variantKey][region][sku]`), `ServiceRates.SpotDiscountPct map[string]map[string]map[string]float64` (`spotDiscountPct`, indexed `[region][os][sku]`, percent 0–100).
  - `PriceResult.SpotDiscountPct float64` and `PriceResult.SpotUnavailable bool`.
- Variant key format: dimension values from the unit's attributes (lowercased), joined as `dim=value` pairs by `,` in `VariantDimensions` order, e.g. `os=windows` or `engine=postgres,multiAZ=false`. A missing attribute takes its `VariantDefaults` value.

Resolution rules in `PriceUnit` when `svc.Variants` is non-empty (new card):
1. Look up `Variants[variantKey][reqRegion][sku]` → source `exact-region`. If the region has no entry for that variant, use the card default region's entry → source `default-region-fallback` with `FallbackRegion` set. No entry for the SKU in either → unmatched.
2. `AttributeMultipliers` and `RegionMultipliers` are **not applied** to variant-priced units.
3. If the unit has attribute `capacityType=spot`: look up `SpotDiscountPct[region][os][sku]` (`os` defaults `linux`; region falls back like step 1); found → `rate × (1 − pct/100)`, set `SpotDiscountPct`; not found → keep the on-demand rate and set `SpotUnavailable=true`.
When `svc.Variants` is empty, behavior is exactly the existing code path.

- [ ] **Step 1: Write failing tests** in `pricer_test.go` using small hand-built `RateCard`s (not the embedded card):
  - `TestPriceUnit_VariantExactRate`: ec2 card with `AttributeMultipliers{"os:windows":1.85}` and `Variants["os=windows"]["us-east-1"]["m5.large"]=0.188`; windows unit → `HourlyUSD==0.188`, `Source==PriceSourceExactRegion` (proves no double multiplier).
  - `TestPriceUnit_VariantDefaultsApply`: unit without `os` attribute resolves `os=linux`.
  - `TestPriceUnit_VariantRegionFallback`: region absent from variants → default-region rate, `Source==PriceSourceDefaultFallback`, `FallbackRegion=="us-east-1"`.
  - `TestPriceUnit_VariantMissingSKUUnmatched`: `Matched==false`.
  - `TestPriceUnit_RDSEngineMultiAZVariant`: dims `["engine","multiAZ"]`, key `engine=postgres,multiAZ=true` → exact rate.
  - `TestPriceUnit_SpotDiscountApplied`: rate 0.096, pct 59 → `HourlyUSD==0.0394` (rounded 4dp), `SpotDiscountPct==59`.
  - `TestPriceUnit_SpotUnavailableFlagged`: no advisor entry → on-demand 0.096, `SpotUnavailable==true`.
  - `TestPriceUnit_LegacyCardUnchanged`: card without `variants` behaves per existing assertions (existing tests must still pass untouched).
  - `TestMergeOverlay_OnVariantCardDoesNotPanic`: overlay `baseRates` merged without touching `Variants`.
- [ ] **Step 2: Run** `go test ./internal/cost/ -run 'TestPriceUnit_|TestMergeOverlay_' -v` → new tests FAIL (undefined fields).
- [ ] **Step 3: Implement** the fields and rules above in `pricer.go`. Normalize `Variants`/`SpotDiscountPct` keys to lowercase in `NewStaticPricer`; include variant regions in `rebuildRegionList`.
- [ ] **Step 4: Run** `go test ./internal/cost/ -v` → all PASS (including pre-existing tests).

### Task 2: Surface spot flags through projector, API and UI

**Files:**
- Modify: `internal/cost/projector.go` (`UnitEstimate`, unit mapping in `projectTarget`), `internal/api/server/cost.go` (`toV1PlanCostProjection`), `api/openapi/v1/openapi.yaml` (`CostUnitEstimate`), regenerated `internal/api/v1/gen.go`, `ui/src/lib/api/schema.d.ts`, `ui/src/lib/api/types.ts` if hand-typed; `ui/src/components/cost-projection-panel.tsx`, `ui/src/lib/views/cost.ts`, `ui/src/app/(dashboard)/page.tsx` (tooltip text).
- Test: `internal/cost/projector_test.go`, `internal/api/server/cost_test.go`, `ui/src/components/__tests__/cost-projection-panel.test.tsx`, `ui/src/lib/views/__tests__/cost.test.ts`.

**Interfaces:**
- Consumes: Task 1 `PriceResult.SpotDiscountPct float64`, `PriceResult.SpotUnavailable bool`.
- Produces: `UnitEstimate.SpotDiscountPct float64` (`spotDiscountPct,omitempty`) and `UnitEstimate.SpotUnavailable bool` (`spotUnavailable,omitempty`); OpenAPI `CostUnitEstimate.spotDiscountPct` (number, double, optional) and `spotUnavailable` (boolean, optional).

- [ ] **Step 1: Write failing tests:** `TestProjectTarget_SpotFieldsPropagate` (projector with a fake `Pricer` returning the two flags → `UnitEstimate` carries them); `TestToV1PlanCostProjection_SpotFields` (API mapping); UI: panel shows text `Spot −59%` for a unit with `spotDiscountPct: 59` and `On-demand price (spot data unavailable)` for `spotUnavailable: true`; `groupUnits` in `cost.ts` must not merge units that differ in either flag.
- [ ] **Step 2: Run** `go test ./internal/cost/ ./internal/api/server/ -run 'Spot' -v` and `cd ui && npx vitest run src/components/__tests__/cost-projection-panel.test.tsx src/lib/views/__tests__/cost.test.ts` → FAIL.
- [ ] **Step 3: Implement** the Go fields and mapping; add the two fields to `CostUnitEstimate` in `openapi.yaml`; run `make generate-openapi` and `cd ui && npm run generate:api`; implement the UI rendering and extend the grouping key. Update the Status Board "Est. monthly savings" hint in `page.tsx` so it names its reference: `…On-demand prices come from the AWS Price List; Spot capacity uses the AWS Spot Instance Advisor average discount (data as published by AWS; may lag), and falls back to the on-demand price as an upper bound when no entry exists. Excludes storage, snapshots and RI/Savings Plan discounts. Best-effort estimate…` (keep the existing sentences about off-hours × 30/7 and exceptions).
- [ ] **Step 4: Run** the commands from Step 2 plus `go build ./...` and `cd ui && npx tsc --noEmit` → PASS.

### Task 3: ratesgen — EC2 and RDS price-list parsers

**Files:**
- Create: `internal/cost/ratesgen/pricelist.go`, `internal/cost/ratesgen/testdata/ec2-excerpt.json`, `internal/cost/ratesgen/testdata/rds-excerpt.json`
- Test: `internal/cost/ratesgen/pricelist_test.go`

**Interfaces:**
- Produces:
  - `type VariantRates map[string]map[string]float64` — `[variantKey][sku]` hourly USD for one region.
  - `type EngineMapping struct{ APIEngine, DatabaseEngine, LicenseModel string }` — e.g. `{"postgres","PostgreSQL","No license required"}`.
  - `func ParseEC2PriceList(r io.Reader) (VariantRates, cost.SourceEntry, error)` — streams `r`; keys `os=linux` / `os=windows`; `SourceEntry.Offer=="AmazonEC2"`, `Version`/`PublishedAt` from the file's `version`/`publicationDate`.
  - `func ParseRDSPriceList(r io.Reader, engines []EngineMapping) (VariantRates, cost.SourceEntry, error)` — keys `engine=<APIEngine>,multiAZ=<bool>`; only `productFamily == "Database Instance"`; deployment `Single-AZ`→false, `Multi-AZ`→true (readable-standby deployments ignored).
- Streaming means `json.Decoder` token reading; never `json.Unmarshal` the whole file.

- [ ] **Step 1: Write failing tests** with hand-trimmed excerpts (a few products + their `terms.OnDemand` entries):
  - `TestParseEC2_PicksOnlyFilteredRows`: excerpt includes a `Dedicated` tenancy row, a `preInstalledSw: SQL Std` row, a non-`Used` capacity row, a `RHEL` row, and the valid Linux and Windows `m5.large` rows → exactly `{"os=linux":{"m5.large":0.096},"os=windows":{"m5.large":0.188}}`.
  - `TestParseEC2_IgnoresZeroPrice` and `TestParseEC2_ConflictingDuplicateErrors` (two different rates for one key → error naming the SKU).
  - `TestParseRDS_EngineAndDeployment`: `MySQL` single 0.171 / multi 0.342, `PostgreSQL` single 0.178; readable-standby row ignored; result keys `engine=mysql,multiAZ=false` etc.
  - `TestParseRDS_LicenseModelSelected`: SQL Server excerpt with `License included` and `Bring your own license` rows; mapping requests `License included` → only that rate is used.
  - `TestParseRDS_UnmappedEngineOmitted`: engines absent from the mapping produce no keys (never default to MySQL).
  - `TestParse_TruncatedInputErrors`: cut-off JSON → error.
- [ ] **Step 2: Run** `go test ./internal/cost/ratesgen/ -run TestParse -v` → FAIL.
- [ ] **Step 3: Implement** the two functions plus helpers; pick the `USD` price dimension of the single OnDemand term; reject rows with more than one OnDemand price dimension.
- [ ] **Step 4: Run** `go test ./internal/cost/ratesgen/ -v` → PASS.

### Task 4: ratesgen — Spot Advisor parser, card assembly, deterministic output, summary

**Files:**
- Create: `internal/cost/ratesgen/spot.go`, `internal/cost/ratesgen/build.go`, `internal/cost/ratesgen/testdata/spot-excerpt.json`
- Test: `internal/cost/ratesgen/spot_test.go`, `internal/cost/ratesgen/build_test.go`

**Interfaces:**
- Consumes: Task 1 schema; Task 3 `VariantRates`, `EngineMapping`.
- Produces:
  - `type SpotAdvisor map[string]map[string]map[string]float64` — `[region][os][instanceType]` percent.
  - `func ParseSpotAdvisor(r io.Reader, lastModified time.Time) (SpotAdvisor, cost.SourceEntry, error)` — `SourceEntry.PublishedAt` is `lastModified` formatted `YYYY-MM-DD` (the file carries no date of its own; the CLI passes the HTTP `Last-Modified`); OS keys lowercased (`linux`/`windows`); entry field `s` is the percent; values outside 0–100 → error; missing `spot_advisor` → error.
  - `type Config struct{ Regions []string; DefaultRegion string; RDSEngines []EngineMapping; MinSKURetention float64; MaxBytes int }`
  - `type Inputs struct{ EC2, RDS map[string]VariantRates /* by region */; Spot SpotAdvisor; Sources []cost.SourceEntry; Previous *cost.RateCard }`
  - `func BuildCard(in Inputs, cfg Config) (cost.RateCard, error)` — sets `Provider "aws"`, `Currency "USD"`, `DefaultRegion`, `Version` = newest source `PublishedAt` date (`YYYY-MM-DD`), `VariantDimensions` (`["os"]`; `["engine","multiAZ"]`), `VariantDefaults` (`os=linux`; `engine=mysql`, `multiAZ=false`), `Source`; guards from Global Constraints (SKU retention, region presence).
  - `func MarshalCard(card cost.RateCard, maxBytes int) ([]byte, error)` — sorted keys, 2-space indent, 4-decimal rates, trailing newline; error above `maxBytes`.
  - `func Summarize(prev *cost.RateCard, next cost.RateCard) string` — markdown: SKU/region count deltas, SKUs added/removed (first 20), price changes beyond ±5% (first 20).

- [ ] **Step 1: Write failing tests:**
  - `TestParseSpotAdvisor_LowercasesOSAndReadsSavings`; `TestParseSpotAdvisor_RejectsOutOfRange` (`s: 120` and `s: -1`); `TestParseSpotAdvisor_RejectsUnknownShape`.
  - `TestBuildCard_Deterministic`: same inputs twice → byte-identical `MarshalCard` output.
  - `TestBuildCard_RejectsSKUDrop`: previous card with 10 EC2 SKUs, new inputs with 8 → error mentioning retention.
  - `TestBuildCard_RejectsMissingRegion`.
  - `TestMarshalCard_RejectsOversize`.
  - `TestBuildCard_VersionFromNewestSource`.
  - `TestSummarize_ReportsAddedRemovedAndPriceChange`.
- [ ] **Step 2: Run** `go test ./internal/cost/ratesgen/ -v` → new tests FAIL.
- [ ] **Step 3: Implement** the signatures above.
- [ ] **Step 4: Run** `go test ./internal/cost/ratesgen/ -v` → PASS.

### Task 5: `gen-aws-rates` CLI, config and Makefile target

**Files:**
- Create: `hack/tools/gen-aws-rates/main.go`, `hack/tools/gen-aws-rates/config.json`
- Modify: `Makefile` (target `generate-cost-rates`, **not** a prerequisite of `generate`)
- Test: `hack/tools/gen-aws-rates/main_test.go`

**Interfaces:**
- Consumes: Task 4 `Config`, `Inputs`, `BuildCard`, `MarshalCard`, `Summarize`, Task 3 parsers.
- Produces: CLI flags `-config` (default `hack/tools/gen-aws-rates/config.json`), `-out` (default `internal/cost/rates/aws.json`), `-summary` (path; written only when the card changed), `-base-url` (default the pricing host; overridable for tests). Exit 0 = up to date or written; non-zero = any failure. Config JSON mirrors `ratesgen.Config` (regions = the 20 current card regions, `defaultRegion: "us-east-1"`, `minSKURetention: 0.9`, `maxBytes: 2097152`, `rdsEngines` mapping for `mysql, postgres, mariadb, aurora-mysql, aurora-postgresql, sqlserver-ex|web|se|ee, oracle-se2, oracle-ee`).
- Behavior: fetch `aws/index.json` first; if every needed offer's version equals the committed card's `source` entries and the spot `Last-Modified` matches, print "up to date" and exit 0 without downloading price files. Retries 3× per file. Writes via temp file + rename only after `BuildCard` and `MarshalCard` succeed.

- [ ] **Step 1: Write failing tests** against an `httptest.Server` serving trimmed fixtures (reuse `ratesgen/testdata`): `TestRun_WritesCardAtomically`; `TestRun_UpToDateSkipsDownloads` (server counts hits: only index requested); `TestRun_404LeavesOutputUntouched` (pre-existing out file unchanged, non-zero error); `TestRun_TruncatedBodyLeavesOutputUntouched`; `TestRun_WritesSummaryOnlyWhenChanged`.
- [ ] **Step 2: Run** `go test ./hack/tools/gen-aws-rates/ -v` → FAIL.
- [ ] **Step 3: Implement** `func run(args []string, stdout io.Writer) error` (the only logic; `main` calls it) and the Makefile target: `generate-cost-rates: ## Regenerate internal/cost/rates/aws.json from official AWS data (network).` running `$(GOCMD) run ./hack/tools/gen-aws-rates/ -summary "$(SUMMARY)"`.
- [ ] **Step 4: Run** `go test ./hack/tools/gen-aws-rates/ ./internal/cost/... -v` and `make -n generate-cost-rates` → PASS / target printed.

### Task 6: Generate the official card, swap it in, add hermetic invariants

**Files:**
- Modify: `internal/cost/rates/aws.json` (generated), numeric expectations in `internal/cost/pricer_test.go`, `internal/cost/projector_test.go`, any executor/API tests that hard-code old rates.
- Create: `internal/cost/rates_card_test.go`

**Interfaces:**
- Consumes: Task 5 CLI; Task 1 schema.
- Produces: `TestEmbeddedCard_Invariants` (hermetic): card parses; `Source.Entries` non-empty with versions; all rates > 0; all configured regions present; `len(embedded bytes) <= 2097152`; each executor test-fixture SKU (m5.large, m6i.large, t3.medium, c6i.large, db.m5.large, db.t3.medium) resolves in `us-east-1` for its service.

- [ ] **Step 1: Ask the user to confirm** before any network run — the first generation streams roughly 8–10 GB (≈485 MB for EC2 `us-east-1` alone; not measured for the other 19 regions). Do not proceed without a yes.
- [ ] **Step 2: Run** `make generate-cost-rates SUMMARY=$TMPDIR/rates-summary.md`; confirm `aws.json` is ≤ 2 MB and the summary lists added SKUs.
- [ ] **Step 3: Write `TestEmbeddedCard_Invariants`**; run `go test ./internal/cost/ -run TestEmbeddedCard -v` → PASS.
- [ ] **Step 4: Run** `go test ./internal/... ./cmd/... ./pkg/... 2>&1 | tail -40`; update tests whose expected prices came from the old card (derive new expectations from `aws.json`, do not weaken assertions; the old `0.096 × 1.20` region-multiplier assertion becomes an exact-rate assertion).
- [ ] **Step 5: Run** `go test ./internal/cost/... ./internal/api/... -v` → PASS. Report the number of regenerated SKUs and the file size to the user.

### Task 7: Scheduled refresh workflow

**Files:**
- Create: `.github/workflows/cost-rates-refresh.yaml`

**Interfaces:**
- Consumes: Task 5 target `make generate-cost-rates SUMMARY=<path>`.

- [ ] **Step 1: Write the workflow:** triggers `schedule: cron "0 3 * * 1"` and `workflow_dispatch`; `permissions: contents: write, pull-requests: write`; steps: checkout, `actions/setup-go@v5` (go 1.26, cache), `make generate-cost-rates SUMMARY=${{ runner.temp }}/summary.md`, then `peter-evans/create-pull-request@v7` with `token: ${{ secrets.COST_RATES_PR_TOKEN || secrets.GITHUB_TOKEN }}`, `branch: chore/cost-rates-refresh`, `title: "chore(cost): refresh AWS rate card"`, `commit-message` same as title, `body-path` the summary, `add-paths: internal/cost/rates/aws.json`. Add a header comment: PRs opened with `GITHUB_TOKEN` do not trigger CI; set `COST_RATES_PR_TOKEN` (PAT or App token) so CI runs, and enable "Allow GitHub Actions to create pull requests".
- [ ] **Step 2: Validate** with `actionlint .github/workflows/cost-rates-refresh.yaml` if installed, otherwise `python3 -c "import yaml,sys; yaml.safe_load(open('.github/workflows/cost-rates-refresh.yaml'))"` → no error. State in the report that the workflow itself was not executed.

### Task 8: User documentation — concept page, executor sections, nav

**Files:**
- Create: `website/docs/concepts/cost-projection.md`
- Modify: `website/docs/user-guides/ec2-executor.md`, `eks-executor.md`, `karpenter-executor.md`, `rds-executor.md`, `noop-executor.md`, `workloadscaler-executor.md`, `website/docs/user-guides/web-ui.md`, `website/mkdocs.yml`

- [ ] **Step 1: Write the concept page** with sections: What it estimates; Algorithm (steps from `internal/cost/projector.go`: region resolution order, unit extraction, pricing precedence incl. variants/spot, off-hours × 30/7, current-cycle progress); Data sources (rate card from AWS Price List + Spot Instance Advisor, restore ConfigMap, connectors, schedule); Accuracy and limits (RI/Savings Plans, storage, exceptions ignored in fleet figure, Spot Advisor is a rolling average of an undocumented dataset, EC2 executor does not capture spot lifecycle, Karpenter `reserved` priced on-demand, transitions not subtracted); How the card is refreshed (weekly PR; link to the generated reference).
- [ ] **Step 2: Add a "Cost projection" section** to each executor guide: what it captures (EC2: instance type + platform; EKS: instance types/counts, capacity type, OS; Karpenter: per-node type/capacity/OS; RDS: class, engine, Multi-AZ, Aurora members), what it cannot see, and a link to the concept page. NoOp and WorkloadScaler: one sentence each on being non-estimable.
- [ ] **Step 3: Add** one sentence and link to `web-ui.md` (Est. monthly savings KPI and plan cost panel); add `Cost Projection: concepts/cost-projection.md` under Concepts in `mkdocs.yml`.
- [ ] **Step 4: Verify** `make docs-build` (requires Docker; if Docker is unavailable, say so and instead check every new link and nav path by hand) completes without warnings about missing pages → PASS.

### Task 9: Generated rate-card reference and `make generate` wiring

**Files:**
- Create: `hack/tools/gen-cost-rate-card-docs/main.go`, `website/docs/reference/cost-rate-card.md` (generated)
- Modify: `Makefile` (new target `docs-cost-rate-card-gen`, added to `generate` prerequisites, same pattern as `docs-executor-params-gen`), `website/mkdocs.yml` (Reference → `Cost Rate Card`)
- Test: `hack/tools/gen-cost-rate-card-docs/main_test.go`

**Interfaces:**
- Consumes: embedded card via `cost.NewEmbeddedAWSPricer` or direct JSON read of `internal/cost/rates/aws.json`.
- Produces: `func render(card cost.RateCard) []byte` — Markdown with card version, currency, default region, source table (offer, URL, version, published), supported regions, per-service SKU count, variant dimensions, spot-coverage counts. No full price table.

- [ ] **Step 1: Write failing tests:** `TestRender_IncludesProvenanceAndCounts` (small card → output contains version, each source URL, SKU count); `TestRender_Deterministic` (two renders equal).
- [ ] **Step 2: Run** `go test ./hack/tools/gen-cost-rate-card-docs/ -v` → FAIL.
- [ ] **Step 3: Implement** `render` and `main` (reads `internal/cost/rates/aws.json`, writes the output path, follows the structure of `hack/tools/gen-executor-params-docs/main.go`); add the Makefile target and nav entry.
- [ ] **Step 4: Run** `make docs-cost-rate-card-gen && git diff --stat website/` shows only the new page; run it twice and confirm no further diff (idempotent).
- [ ] **Step 5: Final verification (no e2e):** `make verify` (generate + fmt + vet, must leave a clean tree apart from this plan's changes — it must not try the network), `make test`, `cd ui && npm test -- --run`. Report results and every unrun check to the user.

---

## Self-review notes

- **Spec coverage:** G1/G3/G5 → Tasks 1, 3, 4, 6; G2 → Tasks 4, 5; G4 → Task 7; G6 → Tasks 8, 9; spot upper-bound flag (§5.3) → Tasks 1, 2; drift layers (§5.4) → Tasks 6 (hermetic) and 7 (scheduled); disclaimer copy (§5.5) → Task 2; PR identity open item → Task 7 header comment and secret name.
- **Not covered, by spec:** EC2 `InstanceLifecycle` capture (follow-up), RI/Savings Plans.
- **Type consistency:** `cost.SourceEntry`/`cost.RateCardSource` (Task 1) are the types used in Tasks 3–5; `VariantRates` keys match Task 1's variant key format; `PriceResult` flags (Task 1) feed Task 2.
