# Design Spec: Web UI Audit Trail

**Date**: 2026-12-31
**Status**: Approved
**Component**: `internal/audit`, `internal/validationwebhook`, `internal/api` (`auth`, `server`), `cmd/controller/app`, `hibernator-ui` (`ui/`), OpenAPI (`api/openapi/v1/openapi.yaml`), Helm Chart (`charts/hibernator/`)

---

## 1. Goals & Problem Statement

The Activity Feed (`GET /api/v1/activity`) gives operators a lightweight, fleet-wide operational view of recent state transitions, but it is **not** a security or governance audit trail:
- It only records a small operational window (200 events) and omits denied/rejected requests.
- It only knows the actor for writes made through `hibernator-api`, not the Kubernetes user or ServiceAccount submitting directly to `kube-apiserver` (`kubectl`, `kubectl-hibernator`, Argo CD, Flux, CI pipelines).
- It is visible to anyone with `statusboard:get` (including `role:readonly`).

### Design Goals
1. **Unified Audit Trail across both write channels:**
   - **Web Console / API (`source: "api"`):** Every mutating operation (`create`, `update`, `delete`, plan control actions, restore edits) plus `403 Forbidden` authorization denials, carrying `actor` (`principal.Subject`), `actorEmail`, and `actorGroups`.
   - **Direct `kube-apiserver` (`source: "kubernetes"`):** Every non-dry-run `CREATE`, `UPDATE`, and `DELETE` (both allowed and webhook-rejected) on all 5 Hibernator CRDs (`HibernatePlan`, `ScheduleException`, `CloudProvider`, `K8SCluster`, `HibernateNotification`), captured via Hibernator's existing admission webhook with the authoritative Kubernetes `AdmissionRequest.UserInfo` (`Username` and `Groups`).
2. **Dedicated Casbin RBAC resource (`audit`, verb `get`, cluster-wide `*/*`):**
   - Excluded from `role:readonly` by default.
   - Automatically granted to `role:admin` (`*, *, */*`) and to a dedicated built-in `role:auditor` (`p, role:auditor, audit, get, */*, allow`).
   - Hidden in the Web UI navigation (`DashboardShell`) unless `/api/v1/me` grants `audit:get`, and enforced at the API route layer (`403 Forbidden`).
3. **Valkey-backed bounded log with in-memory fallback & export:**
   - `10,000` entries / `30-day` TTL in Valkey (`hibernator:audit:entries`, ACL `~hibernator:audit:*`), falling back to a `1,000`-entry in-memory ring when Valkey is unset/unreachable.
   - Filterable, paginated `/audit` Web UI page plus CSV (formula-injection safe) and JSON export (`GET /api/v1/audit/export`).

### Non-Goals
- Not a long-term external SIEM or immutable 365-day Postgres compliance warehouse (the `audit.Store` interface keeps a future Postgres backend drop-in compatible).
- Does not audit read-only `GET` requests (except `403` authorization denials, which *are* audited).
- Does not record full raw Kubernetes object YAML snapshots (keeps entries compact, PII-minimal, and free of Secret payloads; records concise field/annotation change summaries only).

---

## 2. Shared Audit Store (`internal/audit`)

Place the audit domain model and `Store` implementations in a dedicated package **`internal/audit`** so both `internal/validationwebhook` and `internal/api/server` depend on `internal/audit` with zero circular imports.

### 2.1 `Store` Interface & Backends

```go
const (
    DefaultMemoryCapacity = 1000
    DefaultValkeyCapacity = 10000
    DefaultValkeyTTL      = 30 * 24 * time.Hour
)

type Store interface {
    // Append records an audit entry (newest first). Best-effort from callers:
    // failures are logged and must never fail Kubernetes admission or API responses.
    Append(ctx context.Context, entry Entry) error

    // List returns retained entries in newest-first order (up to capacity).
    List(ctx context.Context) ([]Entry, error)

    // Backend reports "valkey" or "memory".
    Backend() string

    // Capacity returns the maximum retained entry count.
    Capacity() int

    // RetentionDays returns the configured TTL in days (30 for Valkey, 0 for in-memory).
    RetentionDays() int

    Close() error
}
```

- **`MemoryStore`** (fallback when `--valkey-addr` / `VALKEY_ADDR` is unset or unreachable):
  - Thread-safe (`sync.RWMutex`) ring buffer with `1,000` capacity.
- **`ValkeyStore`** (automatic when Valkey is enabled, sharing the existing `valkey.Client` in `cmd/controller/app/app.go`):
  - Key: `hibernator:audit:entries` — Valkey `LIST` updated with `LPUSH`, `LTRIM 0 9999`, `EXPIRE 2592000` (30 days).
  - Read via `LRANGE hibernator:audit:entries 0 9999`.
  - No multi-replica deduplication key is needed: each HTTP API call and each Kubernetes admission webhook request is served by **one** controller pod, so every audit entry is naturally written once.
- **Valkey ACL update:**
  - Add `~hibernator:audit:*` to the `hibernator` controller/API ACL user in:
    - `charts/hibernator/templates/valkey-deployment.yaml`
    - `hack/CHART_README.md.gotmpl` → regenerated `charts/hibernator/README.md`
    - `website/docs/user-guides/web-ui.md`

### 2.2 Non-Blocking Webhook Recorder
Admission webhooks run synchronously on the `kube-apiserver` write path (`timeoutSeconds: 5`, `failurePolicy: Fail`). To guarantee audit persistence can **never** block or fail Kubernetes admission:
- Wrap `Store.Append` for the webhook with an asynchronous bounded recorder (`AsyncRecorder`: buffered channel of 256 entries + single background worker goroutine with a `2s` per-append context timeout, dropping with a warning log/metric if the buffer is full).
- On graceful shutdown, drain remaining queued entries up to a short timeout before closing the Valkey client.

---

## 3. Capture Architecture (Two Sources, Zero Duplicates)

### 3.1 Source 1: Web Console / `hibernator-api` (`source: "api"`)
Recorded directly inside `hibernator-api` with the authenticated end-user principal (`principal.Subject`, `principal.Email`, `principal.Groups`):

| Handler / Layer | Action | Outcome(s) | Captured Details |
|---|---|---|---|
| `CreatePlan`, `UpdatePlan`, `DeletePlan` | `plan.create`, `plan.update`, `plan.delete` | `allowed`, `failed` | Spec/suspend summary, K8s rejection reason on failure |
| `RunPlanAction` | `plan.suspend`, `plan.resume`, `plan.override`, `plan.cancel-override`, `plan.restart`, `plan.retry`, `plan.revert` | `allowed`, `failed` | Action parameters (e.g., `until`, `reason`, `targetPhase`, `fresh`), failure message |
| `CreateException`, `UpdateException`, `DeleteException` | `exception.create`, `exception.update`, `exception.delete` | `allowed`, `failed` | Exception type, target plan ref, `purpose`/`reference` summary |
| `CreateConnector`, `UpdateConnector`, `DeleteConnector` | `connector.create`, `connector.update`, `connector.delete` | `allowed`, `failed` | Connector kind (`CloudProvider` / `K8SCluster`), provider/cluster type (never Secret data!) |
| `ApplyRestoreChanges` | `restore.update` | `allowed`, `failed` | Target & key count modified (never raw secret/sensitive values) |
| `auth.Middleware` & `enforceAndAudit` (`403 Forbidden`) | `<resource>.<action>` (e.g., `audit.get`, `plans.delete`, `plans.suspend`) | `denied` | HTTP method + route path, Casbin `(resource, action, object)`, reason `"forbidden"` |

> Note: Read-only `200 OK` `GET` requests (including `GET /api/v1/audit`) are **not** audited to avoid noise; **denied** (`403`) `GET` requests (such as a `role:readonly` user probing `/api/v1/audit`) **are** audited.

### 3.2 Source 2: Direct `kube-apiserver` via Admission Webhook (`source: "kubernetes"`)
Extend `internal/validationwebhook/webhook.go` and `charts/hibernator/templates/webhook.yaml`:

1. **Webhook coverage (`charts/hibernator/templates/webhook.yaml`):**
   - Operations: `["CREATE", "UPDATE", "DELETE"]` (adding `DELETE`).
   - Resources: `hibernateplans`, `scheduleexceptions`, `cloudproviders`, `k8sclusters`, `hibernatenotifications` (adding `k8sclusters`).
   - `sideEffects: NoneOnDryRun` (dry-run requests are validated normally and skipped by the audit hook).
2. **Handler updates (`internal/validationwebhook/webhook.go`):**
   - Register a lightweight pass-through/allow validator for `K8SCluster` (and allow `DELETE` operations cleanly for all 5 kinds—existing `admission.WithValidator` already returns `Allowed` for `Delete` when validators only implement `ValidateCreate`/`ValidateUpdate`, verified with unit tests).
   - After `handler.Handle(ctx, req)` returns `resp`, if `auditRecorder != nil`:
     - Skip if `req.DryRun != nil && *req.DryRun`.
     - Skip if `req.UserInfo.Username == controllerSAUsername` (see §3.3).
     - Record an `audit.Entry`:
       - `source: "kubernetes"`
       - `actor: req.UserInfo.Username` (e.g., `alice@example.com`, `system:serviceaccount:argocd:argocd-application-controller`)
       - `actorGroups: req.UserInfo.Groups`
       - `action`: `create` / `update` / `delete` (or refined action for `HibernatePlan` `UPDATE` when control annotations or `spec.suspend` changed, e.g., `plan.suspend`, `plan.override`, `plan.revert`, `plan.update`!)
       - `resourceKind`: `req.Kind.Kind`
       - `namespace`: `req.Namespace`
       - `name`: `req.Name`
       - `outcome`: `"allowed"` if `resp.Allowed` else `"denied"`
       - `summary` / `reason`: concise diff summary (e.g., `"Updated spec.schedule"`, `"Set annotation override-action=wakeup"`) or `resp.Result.Message` on denial.

### 3.3 Zero Duplicates & Zero Controller Reconciliation Noise
When `hibernator-api` writes to Kubernetes, it authenticates as the controller's own ServiceAccount (`system:serviceaccount:<namespace>:<serviceAccountName>`). Internal controller reconciliation loops (finalizers, status updates, deadline cleanups) use that exact same ServiceAccount.
- **Controller SA resolution (`cmd/controller/app/app.go`):**
  - Determine `controllerSAUsername` automatically at startup:
    1. From Downward API env `CONTROLLER_SERVICE_ACCOUNT` (added to `charts/hibernator/templates/deployment.yaml` via `fieldRef: spec.serviceAccountName`) + `CONTROL_PLANE_NAMESPACE` → `system:serviceaccount:<ns>:<sa>`.
    2. Fallback: decode unverified `sub` claim from `/var/run/secrets/kubernetes.io/serviceaccount/token` if present.
    3. Optional CLI override `--controller-service-account-username` for custom setups/tests.
- Because the webhook skips `req.UserInfo.Username == controllerSAUsername`:
  - `hibernator-api` writes are recorded **once** (with `source: "api"` and the real OAuth/proxy end-user `actor: "github:alice"`).
  - Controller reconciler internal patches never pollute the Audit Trail.
  - Every external `kubectl`, `kubectl-hibernator`, GitOps controller (Argo CD/Flux), or CI ServiceAccount write is captured **once** with `source: "kubernetes"` and its authoritative Kubernetes `UserInfo.Username`!

---

## 4. Casbin Authorization & OpenAPI Contract

### 4.1 Dedicated Casbin Resource (`audit`, verb `get`, cluster-wide `*/*`)
1. **`internal/api/auth/middleware.go`:**
   - Add `ResourceAudit = "audit"`.
2. **`internal/api/auth/route.go`:**
   - Add helper `global(resource, action string) decider` returning `routeDecision{mode: routeModeScoped, resource: resource, action: action, object: "*/*"}`.
   - Register:
     ```go
     route(http.MethodGet, "/audit", global(ResourceAudit, ActionGet)),
     route(http.MethodGet, "/audit/export", global(ResourceAudit, ActionGet)),
     ```
3. **`internal/api/server/server.go` (`GetMe`):**
   - Check `s.enforcer.Enforce(principal, auth.ResourceAudit, auth.ActionGet, "*/*")`.
   - Only emit `{ resource: "audit", actions: ["get"], scope: "*/*" }` in `CurrentUserResponse.Permissions.Rules` when allowed.
4. **Helm default RBAC policy (`charts/hibernator/values.yaml`):**
   - `role:readonly`: **unchanged** — does NOT include `audit`, so read-only users cannot see or access Audit Trail.
   - `role:admin`: unchanged (`p, role:admin, *, *, */*, allow`) — automatically has `audit:get`.
   - Add built-in `role:auditor`:
     ```csv
     # Auditor role: read and export the cluster-wide Audit Trail
     p, role:auditor, audit, get, */*, allow
     ```

### 4.2 OpenAPI Endpoints (`api/openapi/v1/openapi.yaml`)

#### `GET /api/v1/audit` (`ListAuditEntries`)
Query parameters:
- `source` (`api | kubernetes`, optional)
- `outcome` (`allowed | denied | failed`, optional)
- `resourceKind` (`HibernatePlan | ScheduleException | CloudProvider | K8SCluster | HibernateNotification`, optional)
- `namespace` (`string`, optional)
- `action` (`string`, optional — substring or exact action match)
- `actor` (`string`, optional — case-insensitive substring match against `actor` or `actorEmail`)
- `search` (`string`, optional — case-insensitive substring match across `actor`, `actorEmail`, `namespace`, `name`, `action`, `summary`, `reason`)
- `from` (`date-time`, optional — inclusive lower bound)
- `to` (`date-time`, optional — inclusive upper bound)
- `limit` (`integer`, default `50`, min `1`, max `200`)
- `offset` (`integer`, default `0`, min `0`)

Response (`200 OK` — `AuditListResponse`):
```yaml
AuditSource:
  type: string
  enum: [api, kubernetes]

AuditOutcome:
  type: string
  enum: [allowed, denied, failed]

AuditResourceKind:
  type: string
  enum:
    - HibernatePlan
    - ScheduleException
    - CloudProvider
    - K8SCluster
    - HibernateNotification

AuditEntry:
  type: object
  required: [id, timestamp, source, outcome, actor, action, summary]
  properties:
    id:
      type: string
    timestamp:
      type: string
      format: date-time
    source:
      $ref: '#/components/schemas/AuditSource'
    outcome:
      $ref: '#/components/schemas/AuditOutcome'
    actor:
      type: string
      description: End-user principal subject (for API) or Kubernetes UserInfo.Username (for kubernetes).
    actorEmail:
      type: string
    actorGroups:
      type: array
      items:
        type: string
    action:
      type: string
      description: Operation performed (e.g., plan.suspend, plan.update, create, delete, audit.get).
    resourceKind:
      $ref: '#/components/schemas/AuditResourceKind'
    namespace:
      type: string
    name:
      type: string
    summary:
      type: string
    reason:
      type: string
      description: Denial or failure detail when outcome is denied or failed.
    httpMethod:
      type: string
    httpPath:
      type: string

AuditStoreMeta:
  type: object
  required: [backend, capacity, retentionDays, webhookCaptureEnabled]
  properties:
    backend:
      type: string
      enum: [valkey, memory]
    capacity:
      type: integer
    retentionDays:
      type: integer
    webhookCaptureEnabled:
      type: boolean

AuditFacets:
  type: object
  required: [namespaces, actors]
  properties:
    namespaces:
      type: array
      items:
        type: string
    actors:
      type: array
      items:
        type: string

AuditListResponse:
  type: object
  required: [generatedAt, items, total, limit, offset, hasMore, store, facets]
  properties:
    generatedAt:
      type: string
      format: date-time
    items:
      type: array
      items:
        $ref: '#/components/schemas/AuditEntry'
    total:
      type: integer
    limit:
      type: integer
    offset:
      type: integer
    hasMore:
      type: boolean
    store:
      $ref: '#/components/schemas/AuditStoreMeta'
    facets:
      $ref: '#/components/schemas/AuditFacets'
```

#### `GET /api/v1/audit/export` (`ExportAuditEntries`)
- Accepts the same filter query params (`source`, `outcome`, `resourceKind`, `namespace`, `action`, `actor`, `search`, `from`, `to`) plus `format` (`json | csv`, default `json`).
- Returns `application/json` or `text/csv; charset=utf-8` with `Content-Disposition: attachment; filename="hibernator-audit-YYYYMMDD-HHMMSS.<ext>"` and `X-Content-Type-Options: nosniff`.
- CSV cells neutralize spreadsheet formula injection by prefixing values starting with `=`, `+`, `-`, `@`, `\t`, or `\r` with `'`.

---

## 5. Web UI Design (`hibernator-ui`)

### 5.1 Permission-Gated Navigation (`ui/src/components/dashboard-shell.tsx`)
- Read `useCurrentUser()` in `DashboardShell` (reusing the already-cached `/api/v1/me` call—zero extra network request).
- Helper `canReadAudit(me)`: returns `true` iff `me?.permissions.rules` contains a rule with `resource === "audit"` and `actions.includes("get")`.
- Append `{ href: "/audit", label: "Audit Trail", matches: ... }` to `NAV_ITEMS` **only when `canReadAudit(me)` is `true`**.
  - `role:readonly` users never see the "Audit Trail" nav item.
  - `role:auditor` and `role:admin` users see "Audit Trail" alongside `Status Board`, `Connectors`, `Timeline`, `Upcoming`, `Exceptions`.

### 5.2 Audit Trail Page (`ui/src/app/(dashboard)/audit/page.tsx`)
Built around the auditor's core job (*"Who did what, through which channel, and was anything denied?"*), strictly following Hibernator Console tokens (`globals.css`) and `antislop-ui`:

1. **Permission Guard:**
   - If `/api/v1/me` has resolved and `!canReadAudit(me)`, OR if `GET /api/v1/audit` returns `403`, render an honest restricted-access panel explaining that Audit Trail requires `audit:get` (`role:auditor` or `role:admin`) with a link back to Status Board.
2. **Page Header:**
   - Title `"Audit Trail"`, subtitle explaining coverage (Web Console & direct Kubernetes API writes/denials).
   - Honest storage/capture metadata strip:
     - Backend badge: `Valkey · up to 10,000 entries (30d)` OR `In-memory · up to 1,000 entries (single replica, resets on restart)`
     - Webhook badge: `Kubernetes API capture active` OR `Kubernetes API capture off (webhook disabled)`
   - Actions: `Export CSV` and `Export JSON` links/buttons preserving the active filters (using `withBasePath("/api/v1/audit/export?...")`).
3. **Filter Bar (reusing existing `FilterBar` & `Combobox` components):**
   - Search input (debounced 300ms)
   - Source select (`All` · `Web Console / API` · `Kubernetes API`)
   - Outcome select (`All` · `Allowed` · `Denied` · `Failed`)
   - Resource Kind select (`All` · `HibernatePlan` · `ScheduleException` · `CloudProvider` · `K8SCluster` · `HibernateNotification`)
   - Namespace combobox (populated from `response.facets.namespaces`)
   - Time range select (`Last 24h` · `Last 7d` · `Last 30d` · `All retained`)
   - `Reset filters` button when any filter is active.
4. **Audit Table & Expandable Row Detail:**
   - Columns ordered by decision priority:
     1. **Time** (`TimezoneTimestamp` respecting global `Time` mode)
     2. **Outcome** (`Allowed` green / `Denied` red / `Failed` warning badge)
     3. **Source** (`Web UI` / `K8s API` crisp pill)
     4. **Actor** (monospace username/subject, with `actorEmail` subtitle if present)
     5. **Action** (e.g., `plan.suspend`, `UPDATE`, `DELETE`, `audit.get`)
     6. **Resource** (`Kind` + clickable `<AppLink>` to `/plans/{ns}/{name}`, `/connectors/{kind}/{ns}/{name}`, or `/exceptions?namespace=...&search=...`; plain text for deleted resources, `HibernateNotification`, or collection-level denials)
     7. **Summary** (concise headline + denial/failure reason)
   - Clicking a row (or keyboard `Enter`/`Space` on the row expand button) expands an inline detail panel displaying: `Entry ID`, `Actor`, `Email`, `Groups`, `Source`, `HTTP Method & Path` (when API), `Resource`, `Summary`, and `Reason`.
   - `PaginationBar` for paging through matching entries (`limit: 50`, showing `Showing X–Y of Z`).
5. **Honest Empty / Loading / Error States:**
   - Loading: `"Loading audit trail…"`
   - Empty (unfiltered): `"No audit entries recorded yet. Mutations from the Web Console and direct Kubernetes API writes will appear here."`
   - Empty (filtered): `"No audit entries match the current filters."` + `"Reset filters"` button.
   - Error (`503` / network): `"Could not load audit trail."` + `"Retry"` button.

---

## 6. Verification & Testing Plan

- **Go (`internal/audit`, `internal/validationwebhook`, `internal/api/auth`, `internal/api/server`, `cmd/controller/app`):**
  - `internal/audit/store_test.go`: `MemoryStore` ring buffer wrap/order, `ValkeyStore` `LPUSH`/`LTRIM`/`EXPIRE`/`LRANGE` against RESP2 loopback server, `AsyncRecorder` non-blocking behavior + graceful drain.
  - `internal/validationwebhook/webhook_test.go`: `CREATE`/`UPDATE`/`DELETE` across all 5 CRDs (including `K8SCluster`), `UserInfo` actor/groups capture, `DryRun` skip, `controllerSAUsername` skip, and denied-admission recording.
  - `internal/api/auth/route_test.go`: `GET /audit` and `GET /audit/export` enforce cluster-wide `audit:get` on `*/*`; `role:readonly` denied (`403`), `role:auditor` and `role:admin` allowed (`200`).
  - `internal/api/server/audit_test.go`: `GetMe` advertises `audit:get` only when allowed; `ListAuditEntries` filtering/pagination/facets; `ExportAuditEntries` JSON & CSV (including formula-injection neutralization); API write & `403` denial capture.
- **Helm (`charts/hibernator/`):**
  - `helm lint` + `helm template` across all CI fixtures verifying `webhook.yaml` (`DELETE` + `k8sclusters` + `sideEffects: NoneOnDryRun`), `deployment.yaml` (`CONTROLLER_SERVICE_ACCOUNT` downward API env), `valkey-deployment.yaml` (`~hibernator:audit:*` ACL), and `rbac-configmap.yaml` (`role:auditor` present, `role:readonly` excludes `audit`).
- **Frontend (`ui/`):**
  - `ui/src/lib/views/__tests__/audit.test.ts`: `canReadAudit` helper, filter query builder, export URL builder, resource href builder.
  - `ui/src/components/__tests__/dashboard-shell-audit.test.tsx`: `Audit Trail` nav item hidden for `role:readonly`, visible for `role:auditor`/`role:admin`.
  - `ui/src/app/(dashboard)/audit/__tests__/page.test.tsx` (or view helper/component tests): restricted `403` state, table rendering, expandable details, filter reset, empty/error states.
- **Docs:**
  - Update `website/docs/user-guides/web-ui.md` (Audit Trail section, `role:auditor`, Valkey `~hibernator:audit:*` ACL), `website/docs/reference/rest-api.md` (`GET /api/v1/audit`, `GET /api/v1/audit/export`), and `hack/CHART_README.md.gotmpl` → `charts/hibernator/README.md`.
