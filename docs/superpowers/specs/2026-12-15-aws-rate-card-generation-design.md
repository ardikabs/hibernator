# AWS Rate Card Generation & Cost Projection Documentation — Design

Status: **Draft, awaiting approval**
Date: 2026-12-15
Builds on: `2026-12-11-cost-projection-design.md`, `2026-12-12-eks-karpenter-cost-projection-design.md`

## 1. Intent

The cost projection (`internal/cost`) prices captured resources from an embedded rate card,
`internal/cost/rates/aws.json`. Today nothing in the repository says where those numbers came
from, and several are approximations that are not AWS-published figures:

| Item in current card | Status |
|---|---|
| EC2 / RDS `baseRates` (us-east-1) | Origin unrecorded; six spot-checked values match AWS list prices |
| `regionMultipliers` (one flat factor per region) | Origin unrecorded; an approximation |
| `os:windows` ×1.85 (EC2) | Origin unrecorded; flat approximation |
| RDS `engine:*` and `multiAZ:true` multipliers | Origin unrecorded; flat approximations. PostgreSQL is currently priced as MySQL (`db.m5.large`: 0.178 official vs 0.171) |
| `capacityType:spot` ×0.35 | "Rough ~65% heuristic" per the EKS/Karpenter spec; not an AWS figure |

The projection is "best effort", but a best-effort number is only defensible if every input is
traceable. **Goal: every number in the shipped card comes from an official AWS source, the
source and version are recorded in the card, and the card is regenerated from those sources
rather than edited by hand.**

## 2. Goals, non-goals, anti-goals

**Goals**
- G1. Each rate in `aws.json` derives from the AWS Price List (on-demand) or the AWS Spot
  Instance Advisor dataset (spot discount). No hand-typed prices.
- G2. One command regenerates the card deterministically; identical inputs produce identical bytes.
- G3. The card records its provenance (source URLs, source versions/publication dates).
- G4. Regeneration runs on a schedule and opens a refresh PR when AWS data changed.
- G5. Replace the approximations in section 1 with exact official per-region / per-SKU / per-variant rates.
- G6. Document cost projection for users: a concept page, per-executor sections, and a generated
  rate-card reference.

**Non-goals**
- RI / Savings Plan / EDP discounts (commitment-specific; not a list price).
- Non-compute costs (EBS, RDS storage, snapshots, EKS control plane).
- Live pricing lookups at runtime; runners and the controller stay offline.
- Capturing EC2 `InstanceLifecycle` in the EC2 executor so EC2 spot instances price as spot.
  Tracked as a follow-up; documented as a known limitation (see section 8).

**Anti-goals** (failure even if it technically works)
- A PR gate that fails unrelated PRs because AWS changed a price.
- Silently shipping a card that lost SKUs or regions because AWS changed its file format.
- Network access in `make generate`, `make build`, or `docs.yml`.
- Quietly approximating when official data is missing (see section 5, missing-data rule).

## 3. Constraints

- `AGENTS.md`: no auto-commit; e2e tests not run automatically; binaries to `bin/`.
- The card stays `//go:embed`ded; the controller makes no pricing calls at runtime.
- The pricer's public behavior for existing consumers (API shape `PriceSource`, `Matched`,
  `MergeOverlay`) must keep working; the JSON schema change is additive.
- Embedded card size budget: **≤ 2 MB** (my call). If exceeded, restrict to a family allowlist.

## 4. Approaches considered

| # | Approach | Trade-off |
|---|---|---|
| 1 | **Bulk Price List files + Spot Advisor JSON, in-repo Go generator** | No credentials; reproducible by anyone. EC2 files are large (us-east-1 ≈ 485 MB; RDS ≈ 32 MB), so it needs stream parsing and a version short-circuit. |
| 2 | Price List Query API (`GetProducts`) | Small filtered payloads, but needs AWS credentials (OIDC role) in CI and blocks local regeneration. |
| 3 | Keep curated card + a check-only comparison tool | Cheap, but the numbers remain hand-edited, which fails the "official source" goal. |

**Chosen: 1** (stated as my pick; the requester said "go ahead" after seeing the options).
Spot source chosen by the requester: Spot Instance Advisor data per SKU (over dropping the discount or keeping a flat assumption).

## 5. Design

### 5.1 Sources

| Data | Source | Notes |
|---|---|---|
| EC2 on-demand rates | `https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AmazonEC2/current/<region>/index.json` | Filter: shared tenancy, no pre-installed software, capacity status "Used", `RunInstances`; OS Linux and Windows |
| RDS on-demand rates | `.../AmazonRDS/current/<region>/index.json` | Per `databaseEngine` × `deploymentOption` (verified for `us-east-1`) |
| Spot discount | `https://spot-bid-advisor.s3.amazonaws.com/spot-advisor-data.json` | Per region / OS / instance type, integer % savings vs on-demand; rolling average |
| Version check | `.../aws/index.json` (≈ 92 KB) | `publicationDate` and per-offer `currentVersionUrl` |

The Spot Advisor file is AWS-published but is the backing data for a console page, not a
documented API. That caveat is recorded in the card's provenance and in the docs.

### 5.2 Generator

- New tool `hack/tools/gen-aws-rates/` (same family as the existing `gen-*` tools), target
  `make generate-cost-rates`. **Not** part of `make generate`.
- Stream-parses the large files (no full in-memory load). Regions = the set already supported by the card.
- Deterministic output: sorted keys, fixed numeric precision, no timestamps other than source dates.
- Card `version` derives from the newest source publication date. A `source` block records, per input:
  URL, version / publication date, and (spot) `Last-Modified`.
- Short-circuit: if every offer's current version equals what the committed card records, exit without downloading.
- **Hand-set inputs live elsewhere.** Anything not derivable (the region list, the
  RDS API-engine → price-list-engine mapping table, size/coverage thresholds) lives in a small
  reviewed config the generator reads, not in the generated file.

### 5.3 Card schema (additive)

The multiplier model is replaced by exact rates **in the shipped card**:
- Exact per-region rates (`regionOverrides` already exists; it becomes the primary store).
- Variant dimension per service: EC2 `os`; RDS `engine` × `multiAZ`. Exact rate per (region, SKU, variant).
- Spot: per (region, OS, SKU) discount percentage from the Advisor.
- The pricer prefers exact rates. The multiplier path remains only for `MergeOverlay` and old cards.

Exact key layout is left to the builder, subject to the size budget and to keeping `PriceUnit`'s existing result type.

**Missing-data rule (my call).**
- No official on-demand rate for a unit → `Matched=false` (target becomes `partial`), as today. Never guess.
- No Spot Advisor entry for a spot unit → price at the on-demand rate and mark the unit's price source
  so the UI shows it as an upper bound. Unlike on-demand, this keeps the unit counted, with a visible flag.

### 5.4 Drift detection

Two layers, because AWS data is not hermetic:

1. **PR gate (hermetic, no network):** Go tests validating the committed card: parses; `source`
   present; all rates > 0; supported regions present; every SKU used by executor test fixtures
   resolves; deterministic-output golden test of the generator against small recorded fixtures.
2. **Scheduled refresh (weekly):** workflow runs `make generate-cost-rates`. If the card changed, it
   opens a PR from a fixed branch with a summary (SKU/region count delta, price changes beyond a
   threshold, added/removed SKUs). Sanity guards fail the run (no PR) when SKU count drops
   > 10% (my call), a required price-list attribute is missing, or a region disappears.

### 5.5 Documentation (G6)

- New concept page `website/docs/concepts/cost-projection.md`: algorithm, data sources, accuracy and limits.
- A short "Cost projection" section in the EC2, EKS, Karpenter and RDS executor guides (what each
  captures, what it cannot see), linking to the concept page; NoOp / WorkloadScaler state they are not estimable.
- One line and link in `web-ui.md`.
- Generated `website/docs/reference/cost-rate-card.md` rendered from the committed `aws.json`
  (hermetic, included in `make generate` and covered by the existing `docs.yml` diff check).
- Update the dashboard / panel disclaimer text to describe spot handling and upper-bound flags.
- Update `mkdocs.yml` navigation.

## 6. Testing

- Generator: unit tests on trimmed recorded price-list / advisor excerpts under `testdata/`; golden output.
- Pricer: exact-region, variant (Windows, engine × Multi-AZ), spot, missing-spot, unmatched cases.
- No network in any test. E2E suite untouched.

## 7. Left to the builder

Exact JSON layout and key encoding; which instance families / regions fit the size budget;
parser performance tuning; exact thresholds for the PR summary; workflow file naming.

## 8. Open items and known limitations

- **PR creation identity (needs a decision).** PRs opened with the default `GITHUB_TOKEN` do not
  trigger other workflows, so the refresh PR would not run CI. A PAT or GitHub App token is needed
  for CI to run on it.
- **EC2 executor does not capture lifecycle.** EC2 spot instances will still price as on-demand
  until a follow-up change captures `InstanceLifecycle`. EKS and Karpenter are unaffected.
- **Karpenter `reserved` capacity** (if present) is priced as on-demand.
- RI / Savings Plan coverage can make projected savings overstated; documented, not modelled.
- The Spot Advisor dataset has no stability guarantee; the generator must fail loudly if its shape changes.
