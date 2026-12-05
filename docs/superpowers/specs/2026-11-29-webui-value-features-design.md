# Web UI Value Features (beyond management) — Design

- Date: 2026-11-29
- Status: approved (P1 architecture finalized; ready for planning and execution)
- Component: `hibernator-api` (Go, same binary as controller), `hibernator-ui` (Next.js BFF + frontend in `ui/`)
- Related: `api/v1alpha1/hibernateplan_types.go`, `api/v1alpha1/scheduleexception_types.go`,
  `internal/scheduler`, `cmd/kubectl-hibernator/common/schedule.go`,
  `cmd/kubectl-hibernator/cli/preview`, `internal/restore`, `api/streaming/v1alpha1`,
  `internal/metrics`, RFC 0006 / 0009 (notifications), `2026-11-19-connector-reconciler-design.md`

## Intent and why

We plan to build a dedicated Web UI for Hibernator using a BFF architecture, where the
backend is the Hibernator **API Server** (a Hibernator component, not the Kubernetes
`kube-apiserver`). A UI that only does CRUD on
`HibernatePlan` / `ScheduleException` duplicates `kubectl` and GitOps,
so it is not worth maintaining on its own.

**Positioning.** `hibernator-api` + `hibernator-ui` is an **additional way to manage
Hibernator resources**, offered as an alternative to GitOps. It does not depend on the
`kubectl-hibernator` CLI plugin and does not replace it. That plugin stays a kubectl-only
tool and is not a client of `hibernator-api`. All three channels (GitOps, kubectl/plugin,
UI) end up writing the same CRDs.

This spec lists **what the UI should offer beyond management** so that it earns its
maintenance cost, and puts those features in priority order. The guiding test for every feature:

> Does it answer a question that `kubectl` + Grafana cannot answer easily?

The main value is **visibility across plans and exceptions**: an operator or developer
can see, in one place, which environments are available right now, which are
hibernated and why, and what will happen next.

## Personas

| Persona | Primary question | Today |
|---|---|---|
| **Platform operator** (owns Hibernator) | "Is hibernation healthy across the fleet? What failed last night?" | `kubectl get hibernateplans -A`, per-plan `describe`, Grafana for metrics |
| **Plan owner / team lead** | "What does my schedule do next week, after all exceptions?" | `kubectl hibernator preview <plan>` (one plan at a time) |
| **Developer (non-K8s)** | "Is my env up? Can I get it back for 2 hours?" | Ask the platform team on Slack |
| **Manager / FinOps** (lowest priority) | "Is this worth it?" | Nothing |

## Goals

- One view of **current environment state** across all plans, namespaces and connectors.
- One view of **upcoming schedule** across all plans, with exceptions and suspensions applied.
- Make **execution reliability** and **wakeup readiness** visible, so users trust hibernation.
- Prepare for **self-service** (wake requests, approvals) for users without K8s access.
- Offer **UI-based management** of plans and exceptions as an alternative to GitOps.
- Keep the CRDs as the single source of truth. The UI and BFF are a layer on top of them.

## Non-goals

- Not a general Grafana replacement. Export metrics and link out.
- Not a raw YAML editor. Management uses forms over CRD fields; YAML export is offered
  for teams that move to GitOps.
- No feature parity requirement with `kubectl-hibernator`. The plugin and the UI change
  independently of each other.
- No state that exists only in the UI. Every UI write turns into a CRD change; the
  ledger only records history and audit.
- Savings/ROI is in scope only as the **lowest-priority** phase (see P4).

## Data sources today (fact check)

What the existing API already provides, and what is missing:

| Need | Available today | Gap |
|---|---|---|
| Current phase per plan | `status.phase`, `lastTransitionTime`, `currentOperation`, `operationTrigger` | None |
| Per-target state of current run | `status.executions[]` (state, attempts, message, started/finished, jobRef, logsRef, restoreRef) | Only the current cycle |
| Run history | `status.executionHistory[]` (`ExecutionCycle` with shutdown/wakeup summaries) | **Capped at 5 cycles**; lost when plan is deleted |
| Active exceptions | `status.exceptionReferences[]`, `appliedExceptionOverride`, `planSnapshot` | None for current state |
| Upcoming events | `internal/scheduler.ScheduleEvaluator` + `cmd/kubectl-hibernator/common.ComputeUpcomingEvents` | Logic lives in the **CLI package**; needs moving to a shared package for the API Server |
| Restore readiness | Restore ConfigMaps via `internal/restore` (`RestoreData.IsLive`, `Skipped`) | Not summarized anywhere; per-resource sizing differs by executor |
| Live logs | `api/streaming/v1alpha1` (runner → controller gRPC) | Not exposed outside the controller |
| Connector health | Connector reconciler design (2026-11-19) adds status | Depends on that work landing |
| Audit (who did what) | K8s events (expire, ~1h default) | **No lasting audit** |
| Cost | Nothing | Requires pricing data + ledger (P4) |

**Main architectural finding:** P1 can be built almost entirely from live CRD
state. P2–P4 all depend on a **lasting event/run ledger** owned by `hibernator-api`.
That ledger is the core shared investment.

## Feature catalog

### P1 — Visibility (MVP, read-only)

The reason to adopt the UI. Mostly computed from live CRD state.

#### F1. Environment status board
- Grid/list of every plan and target: `Active`, `Hibernating`, `Hibernated`, `WakingUp`,
  `Suspended`, `Error`, `Pending`.
- Shows **why** it is in that state: scheduled window, exception name/type, suspended,
  manual override (RFC 0010 control intent), error message.
- Filter and group by namespace, team label, connector, executor type, environment label.
- "Available now" filter: answers *"which envs can I use right now?"*.
- Source: `HibernatePlan.status` + `ScheduleException.status`.

#### F2. Fleet schedule timeline
- Gantt-style timeline (today / 7 days / 30 days) with one row per plan (expandable to targets).
- Layers: base off-hours, `extend` windows, `suspend` windows, `replace` windows, applied
  overrides, and past actual execution (from history).
- "Now" marker; hover shows the next hibernate/wakeup event and its cause.
- Source: shared schedule evaluation (extract `ComputeUpcomingEvents` from the CLI) run
  per plan with its active exceptions.

#### F3. Upcoming events feed
- Chronological list across all plans: "in 2h 10m — `staging-db` hibernates (base schedule)",
  "tomorrow 07:00 — `dev-eks` wakes (exception `release-freeze` ends)".
- Useful for on-call and for announcing downtime.
- Possible later: iCal feed per plan/team (low effort once F2 exists).

#### F4. Plan detail with run drill-down
- Current cycle: stage/DAG view (from `spec.execution.strategy` + `status.executions`),
  per-target attempts, duration, message, links to restore ConfigMap and Job.
- Live runner logs while a run is in progress (from the streaming service through the BFF).
- History: last N cycles (5 from status in P1; unlimited once the ledger exists in P2).

#### F5. Wakeup readiness
- Per target: restore data present? captured live (`IsLive`)? skipped keys and reasons?
- Plan-level badge: "Ready to wake / Degraded / Unknown".
- Addresses the main user fear: *will my stuff come back?*
- Source: restore ConfigMaps via `internal/restore`.

#### F6. Exception overview
- All `ScheduleException`s across namespaces: type, valid range, state, target plans.
- Highlight exceptions expiring soon, stale/expired ones still present, and plans with
  unusually many exceptions (a sign the schedule needs redesign).

### P2 — Reliability & trust (needs the ledger)

#### F7. Lasting execution history
- Unlimited per-cycle and per-target history kept in the API Server, surviving
  plan deletion and the 5-cycle cap.
- Basis for F8, F9, F12 and P4.

#### F8. Health & reliability metrics
- Per plan/target/executor: shutdown and wakeup success rate, mean time to hibernate,
  mean time to restore, retry rate, top failure reasons, flaky targets.
- Fleet-level summary for operators.

#### F9. Drift detection
- Detect resources changed while hibernated (e.g. node group resized, RDS started
  out of band, AWS RDS 7-day automatic start).
- Requires a periodic read-only check by executors or connectors; design separately.

#### F10. Conflict detection
- Same resource targeted by more than one plan; overlapping or contradicting exceptions;
  windows that never trigger.
- Partly possible in P1 for plan-level checks; resource-level checks need the
  resource inventory (F11).

#### F11. Resource inventory
- Every concrete cloud/K8s resource touched by Hibernator (from restore data keys),
  grouped by executor, connector, account/project, team.
- Shows current state and the plan that owns it.

### P3 — Self-service & governance

#### F12. Audit trail
- Who suspended, overrode, retried, reverted, or created exceptions, and when.
- Stored in the ledger; covers both UI and non-UI (kubectl/GitOps) changes by watching CRDs.

#### F13. Self-service wake request
- "Wake my env for N hours" for users without K8s access. Implemented as creating a
  short-lived `ScheduleException` through the API, so it stays CRD-native.
- Policy limits (max duration, allowed plans, blocked environments) enforced in the BFF/API.

#### F14. Approval workflow
- Wake/extend requests routed to the plan owner; approve through the UI or Slack (builds on
  RFC 0006 / 0009 notification delivery).

#### F15. Guided plan builder (onboarding)
- Pick targets (discovered through connectors), pick a schedule template, preview
  (F2), output YAML for GitOps or apply through the API.
- Connector health shown inline (depends on connector reconciler).

### P4 — Savings & ROI (lowest priority)

Deferred on purpose. It depends on the P2 ledger and on per-executor sizing data
that is not consistently captured today.

#### F16. Estimated avoided cost
- `estimated savings ≈ Σ(hourly rate × hours actually hibernated) − costs hibernation adds`.
- Executors emit a small cost footprint at shutdown (instance type/tier, count, region,
  engine). The API Server keeps hibernated intervals in the ledger, and a pluggable
  price source supplies rates (static rate card first, cloud pricing APIs later).
- Shown as an **estimate based on on-demand list prices**, never as billed savings.

#### F17. Coverage & opportunity
- Share of non-production resources under a plan; resources never hibernated.
- Later: idle-window suggestions from external traffic metrics.

Known gaps for P4 (from investigation):

| Executor | Captured today | Enough to price? |
|---|---|---|
| RDS | `InstanceType`, `WasRunning` | Mostly (storage still billed while stopped) |
| CloudSQL | `Tier`, `Status` | Yes |
| EC2 | `InstanceID`, `WasRunning` | No (no instance type) |
| EKS | desired/min/max | Partially (no instance type) |
| GKE | node counts | Partially (no machine type) |
| Karpenter | NodePool spec | No (actual nodes are dynamic) |
| WorkloadScaler | replicas | No (savings are indirect; risk of counting the same savings twice with node executors) |

Things that reduce real savings: EBS/RDS storage, EKS control plane fee, snapshots from
`snapshotBeforeStop`, RDS 7-day automatic start, early wakeups/exceptions,
partial failures, RI/Savings Plan/CUD discounts.

## Priority summary

| Phase | Features | Depends on |
|---|---|---|
| **P1 — MVP** | F1 status board, F2 timeline, F3 upcoming feed, F4 plan drill-down, F5 wakeup readiness, F6 exception overview | API Server reading CRDs; shared schedule package; streaming exposed through BFF |
| **P2** | F7 lasting history, F8 health metrics, F9 drift, F10 conflicts, F11 inventory | **Ledger** in the API Server |
| **P3** | F12 audit, F13 self-service wake, F14 approvals, F15 plan builder | Ledger, authn/authz in BFF, notification integration |
| **P4** | F16 estimated savings, F17 coverage | Ledger, executor cost footprint, price source |

## Cross-cutting requirements

- **CRD remains source of truth.** Writes from the UI go through the API and turn into
  CRD changes (plans, exceptions, annotations). The ledger only *records* what happened.
- **Shared schedule logic.** Move upcoming-event computation out of
  `cmd/kubectl-hibernator/common` into a reusable package (e.g. under `internal/scheduler`
  or `pkg/`) so `kubectl-hibernator`, the controller and `hibernator-api` share one
  implementation and give the same answers. This is shared code only; the plugin does not call the API.
- **Coexisting with GitOps & label convention.** Because the UI is an alternative channel,
  it must not fight GitOps for the same object (see D10, D11):
  - UI edits of `HibernatePlan` or `ScheduleException` are allowed ONLY for resources
    carrying `app.kubernetes.io/managed-by: hibernator` OR "naked" resources (e.g., created
    via `kubectl` / `kubectl-hibernator`) without GitOps ownership markers.
  - Resources carrying GitOps ownership markers (e.g., `argocd.argoproj.io/instance` label,
    `argocd.argoproj.io/tracking-id` annotation, `kustomize.toolkit.fluxcd.io/name`,
    `helm.toolkit.fluxcd.io/name`) are **read-only** for direct edits in the UI, with a
    banner showing their GitOps source. Creating a separate `ScheduleException` targeting a
    GitOps-managed plan remains allowed.
  - **Label convention:** UI/API-created resources set `app.kubernetes.io/managed-by: hibernator`
    (not `hibernator-ui`). ALL resources created by Hibernator — including controller-created
    resources (runner Jobs/Pods, connector probe Jobs/Pods, restore ConfigMaps),
    `kubectl-hibernator` resources, Helm/kustomize manifests, and `hibernator-api`-created
    resources — MUST carry `app.kubernetes.io/part-of: hibernator`.
- **Multi-tenancy.** Views are filtered by namespace/team; Casbin in `hibernator-api`
  enforces namespace/plan scoping from OAuth2 user/group claims in the BFF-issued JWT.
- **Time zones.** Plans carry their own timezone; the UI shows both plan-local time and
  the viewer's local time.

## Architecture decisions (brainstorming, 2026-11-29)

| # | Topic | Decision |
|---|---|---|
| D1 | API Server placement | Separate Deployment next to the controller; reads CRDs through the K8s API (informers). No coupling to controller internals. |
| D2 | Multi-cluster | One API Server per Hibernator installation (single cluster) for v1. |
| D3 | Storage | **Postgres** (lasting ledger, audit, history) and **Valkey** are required. |
| D4 | Valkey roles | (a) Pub/sub fan-out of live updates to SSE/WebSocket clients across BFF replicas; (b) cache of computed views (status board, timeline). Not a session store. |
| D5 | Ledger ingestion | API Server watches CRDs and turns status diffs into ledger events. Works for any writer (UI, kubectl, GitOps). |
| D6 | AuthN | *Revised 2026-12-02: BFF to API trust is now Kubernetes workload identity (ServiceAccount token + TokenReview), see `2026-12-02-webui-k8s-auth-design.md`; the "Argo CD style" comparison below is inaccurate for SSO, where Argo CD verifies the IdP/Dex ID token through JWKS. The BFF-signed JWT remains as the explicit `jwt` auth mode.* Stateless JWT, no session store. Users log in with GitLab / GitHub OAuth2 apps; the **BFF issues its own signed JWT** after login (Argo CD style) and discards the provider token. `hibernator-api` verifies that JWT. Non-UI machine clients are out of scope for v1 (see Q-B6). |
| D7 | AuthZ | **Casbin is authoritative** for UI/API users, modelled after Argo CD RBAC (policy CSV + group → role mapping; subjects are OAuth users/groups or ServiceAccounts). The API Server talks to K8s with its **own ServiceAccount** (revised: see D9); it does not impersonate users. |
| D8 | Components & naming | Two components: **`hibernator-api`** (the API Server) and **`hibernator-ui`** (BFF + frontend). See responsibilities below. |
| D9 | Deployment mode | *Revised 2026-12-01.* `hibernator-api` runs in the **controller binary and process** as an optional component, toggled by `--enable-api-server` (default off), the same way `--enable-streaming` toggles the runner servers. It is no longer a separate Deployment and there are no run modes. The API runnable does not need leader election, so every controller replica serves it. An API that fails to bind its listener stops the process like any other runnable, since that failure is a misconfiguration. Trade-off: the API now uses the controller's ServiceAccount (broader than the former least-privilege API role) and scales with controller replicas instead of on its own. Revises D1: same binary and same Deployment. |
| D10 | GitOps coexistence & editability | UI edits of `HibernatePlan` and `ScheduleException` are allowed only for `app.kubernetes.io/managed-by: hibernator` resources or naked resources (e.g. `kubectl` / `kubectl-hibernator`) lacking GitOps markers. Resources with GitOps markers (Argo CD `argocd.argoproj.io/instance` label / `argocd.argoproj.io/tracking-id` annotation; Flux `kustomize.toolkit.fluxcd.io/name`, `helm.toolkit.fluxcd.io/name`) are read-only for edits; creating separate `ScheduleException` objects targeting them remains allowed. |
| D11 | Label convention | Resources created by `hibernator-api` set `app.kubernetes.io/managed-by: hibernator` (not `hibernator-ui`). All resources created by Hibernator — including controller-created runner Jobs/Pods, connector probe Jobs/Pods, restore ConfigMaps, CLI-created resources, and Helm/kustomize manifests — carry `app.kubernetes.io/part-of: hibernator`. |
| D12 | BFF & UI stack / repo layout | `hibernator-ui` uses Next.js (App Router BFF + frontend) and lives in the monorepo under `ui/` (next to `website/` docs). |
| D13 | API protocol | `hibernator-api` exposes a versioned REST + OpenAPI 3 API (`/api/v1/...`) over Go `net/http`, with a generated TypeScript client consumed by `ui/`. |
| D14 | Live runner logs | Controller streaming server (`internal/streaming/server/service.go`) publishes runner logs and progress to Valkey pub/sub (optional/non-blocking so controller never depends on Valkey). `hibernator-api` subscribes and serves SSE; `hibernator-ui` relays SSE to browsers. |
| D15 | Casbin policy storage & operational defaults | Casbin policies live in a Kubernetes ConfigMap (Argo CD style, hot-reloaded on watch). JWTs use short lifetimes plus an optional Valkey deny-list on explicit logout. P2 Postgres ledger retention defaults to configurable 90d execution history / 365d audit. |

Component responsibilities (D8):

| `hibernator-api` (API Server) | `hibernator-ui` (BFF + frontend) |
|---|---|
| Versioned API, consumed by `hibernator-ui` | Serves the SPA |
| Verifies the BFF-issued JWT | OAuth2 login flow (GitLab/GitHub), issues the signed JWT, cookie handling |
| **Casbin authz enforced here**, the single place permissions are checked | View-shaped aggregation for screens (status board, timeline) |
| Reads CRDs; writes exceptions/annotations with its own ServiceAccount (revised: see D9) | Relays SSE/WebSocket live updates to browsers |
| Ledger ingestion (CRD watch → Postgres), audit trail | No direct K8s access, no Postgres access |
| Shared schedule evaluation, publishes live events to Valkey | Uses Valkey for view cache / pub-sub fan-out |

Rule: the BFF holds **no authorization logic of its own**. It only shapes data. Every
permission decision lives in `hibernator-api`.

Consequences:
- The API Server's ServiceAccount needs read access to Hibernator CRDs, restore ConfigMaps
  and Jobs. Write access is needed only for the CRDs that P3 creates or edits (exceptions, plan annotations).
- Because K8s RBAC does not protect UI users, Casbin policies must cover
  namespace/plan scoping, and every write must be logged in the audit trail (F12).
- Revoking access requires short JWT lifetimes plus refresh; there is no session store.

## Open questions (for follow-up brainstorming)

- ~~**Q-B1:** Do we need a JWT revocation list (deny-list in Valkey) or are short token lifetimes enough?~~ Resolved by D15.
- ~~**Q-B2:** Where do Casbin policies live: a ConfigMap (GitOps-friendly, Argo CD style) or Postgres?~~ Resolved by D15.
- ~~**Q-B3:** BFF and API Server: one binary/Deployment for v1, or split from day one?~~ Resolved by D8/D9.
- ~~**Q-B4:** Ledger retention: how long do we keep history and audit records (e.g. 90 days of history, 1 year of audit)?~~ Resolved by D15.
- ~~**Q-B5:** Live runner logs (F4).~~ Resolved by D14.
- **Q-B6 (deferred post-v1):** Do we later need non-UI machine clients of `hibernator-api` (e.g. CI pipelines
  requesting a wake)? If so, add K8s ServiceAccount JWTs via TokenReview. Deferred; not for `kubectl-hibernator`.
- ~~**Q-B7:** GitOps coexistence: is the proposal right (Git-managed objects are read-only in the UI, exceptions still allowed)?~~ Resolved by D10/D11.

Resolved from the earlier question list: placement (D1/D9), storage (D3), ingestion (D5),
multi-cluster (D2), auth (D6/D7/D15), live updates (D4, through Valkey pub/sub),
live runner logs (D14), GitOps coexistence & labels (D10/D11), stack & API protocol (D12/D13).