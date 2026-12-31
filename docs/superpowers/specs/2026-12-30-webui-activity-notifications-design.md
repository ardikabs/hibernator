# Design Spec: Web UI Activity Feed & Notifications

**Date**: 2026-12-30
**Status**: Approved
**Component**: `hibernator-api` (`internal/api/`), `hibernator-ui` (`ui/`), OpenAPI (`api/openapi/v1/openapi.yaml`)

---

## 1. Goals & Problem Statement

Today, `hibernator-api` watches `HibernatePlan`, `ScheduleException`, `CloudProvider`, and `K8SCluster` resources via controller-runtime informers (`internal/api/server/watch.go`) and pushes minimal change signals (`plan.updated`, `exception.updated`, `connector.updated`) over `/api/v1/stream/events` so views know when to refetch. However:

1. **No recent activity memory**: Returning to the console shows current state only—not the sequence of transitions, manual actions, exception activations, or connector health changes that just happened.
2. **No live alerting for critical transitions**: If a `HibernatePlan` enters `Error` or a connector degrades while the operator is viewing another screen, nothing surfaces that transition immediately.
3. **No database dependency**: The console currently runs cleanly with only Kubernetes informers and optional Valkey. Activity notifications should fit that zero-DB deployment model cleanly today while staying compatible with a future Postgres ledger (Web UI P2).

### Design Goals
- Surface **fleet-wide recent activity** across `HibernatePlan`, `ScheduleException`, `CloudProvider`, and `K8SCluster` with strict noise suppression (semantic transitions only—never informer resyncs or cosmetic updates).
- Store a **bounded recent feed** server-side (`MemoryActivityStore` by default; shared `ValkeyActivityStore` when `--valkey-addr` is configured) seeded on cold start from recent CRD status and `executionHistory`.
- Stream live activity over the **existing `/api/v1/stream/events` SSE connection** with identical per-item Casbin RBAC filtering and zero new Casbin resource types.
- Present activity via a **topbar Notification Bell** with unread count badge, an accessible **Activity Feed popover/drawer**, and **quiet toasts for high-severity (`error` / `warning`) live events only**.
- Track unread / "mark as read" state in **browser `localStorage`** scoped per signed-in user (`principal.subject`), synchronized across browser tabs.

### Non-Goals
- Not a durable, unlimited compliance audit log (that belongs to Web UI P2 Postgres ledger, F7/F12).
- Not a replacement for `HibernateNotification` external sinks (Slack, Telegram, Webhook).
- No browser Push API / OS desktop notifications in v1.
- No per-user server-side preferences or read-state sync in v1.

---

## 2. Activity Event Taxonomy & Noise Suppression

Kubernetes informers fire `UpdateFunc` on every status tick (runner progress, `observedGeneration`, finalizers, resyncs). `watch.go` must compare `(oldObj, newObj)` with explicit semantic diff functions and emit an `ActivityEvent` **only** for meaningful state or intent transitions.

### 2.1 Severity Semantics
Severities have strict, non-overlapping meanings so visual urgency stays trustworthy:

| Severity | Meaning | Triggers live toast? |
|---|---|---|
| `error` | Operation or lifecycle failure requiring attention | Yes (stays until dismissed) |
| `warning` | Operational degradation or broken link requiring attention | Yes (auto-dismisses after 10s, pauses on hover/focus) |
| `success` | Completed cycle transition or recovery to healthy state | No |
| `info` | Routine lifecycle progression, CRUD, or manual operator action | No |

### 2.2 Semantic Event Matrix

| Category | Event `kind` | Trigger / Diff Condition | Severity | Example `title` / `detail` |
|---|---|---|---|---|
| `plan` | `plan.created` | `HibernatePlan` `Add` (non-initial) or `POST /plans` | `info` | `Plan staging-app created` |
| `plan` | `plan.deleted` | `HibernatePlan` `Delete` or `DELETE /plans/...` | `info` | `Plan staging-app deleted` |
| `plan` | `plan.failed` | `status.phase` transitions into `Error` (from any non-`Error` phase) | `error` | `staging-app entered Error` / `<status.errorMessage>` |
| `plan` | `plan.recovered` | `status.phase` transitions out of `Error` to a non-`Error` phase | `success` | `staging-app recovered to Active` (or `Hibernating` / `Hibernated`) |
| `plan` | `plan.phase_changed` | `Hibernating → Hibernated` or `WakingUp → Active` | `success` | `staging-app is now Hibernated` / `staging-app is now Active` |
| `plan` | `plan.phase_changed` | Transition into `Hibernating`, `WakingUp`, or `Suspended` (when not already covered by `plan.recovered`) | `info` | `staging-app started Hibernating` / `staging-app suspended` (`trigger` in detail) |
| `plan` | `plan.action` | `POST /plans/{ns}/{name}/actions/{action}` (`suspend`, `resume`, `override`, `cancel-override`, `restart`, `retry`, `revert`), or external control annotation added/changed (`kubectl`/GitOps), or `spec.suspend` toggled | `info` | `alice triggered override on staging-app` / `Manual revert requested on staging-app` |
| `exception` | `exception.created` | `ScheduleException` `Add` (non-initial) or `POST /exceptions` | `info` | `Exception release-freeze created` / `awake for staging-app` |
| `exception` | `exception.deleted` | `ScheduleException` `Delete` or `DELETE /exceptions/...` | `info` | `Exception release-freeze deleted` |
| `exception` | `exception.state_changed` | `status.state` changes to `Active` or `Expired` | `info` | `Exception release-freeze is now Active` / `Expired` |
| `exception` | `exception.state_changed` | `status.state` changes to `Detached` | `warning` | `Exception release-freeze is Detached` / `Target plan staging-app no longer exists` |
| `connector` | `connector.created` | `CloudProvider` / `K8SCluster` `Add` (non-initial) or `POST /connectors` | `info` | `CloudProvider aws-dev created` |
| `connector` | `connector.deleted` | `CloudProvider` / `K8SCluster` `Delete` or `DELETE /connectors/...` | `info` | `K8SCluster dev-eks deleted` |
| `connector` | `connector.degraded` | `status.ready` flips `true → false`, OR `Ready` condition transitions to `False` with a failure reason (explicitly excluding `NotInUse` and `Unverified`) | `warning` | `CloudProvider aws-dev is Not Ready` / `<Ready condition message or status.message>` |
| `connector` | `connector.recovered` | `status.ready` flips `false → true` | `success` | `CloudProvider aws-dev is Ready` |

### 2.3 Explicit Noise Exclusions
The following informer updates **must not** generate an `ActivityEvent`:
- Periodic informer resyncs (`oldRV == newRV`, already filtered by `isNoopUpdate`).
- Initial list replay (`isInInitialList == true`) — handled instead by the one-time cold-start seed pass (§3.2).
- `HibernatePlan` execution progress updates within the same phase (e.g., per-target `executions[]` progress ticks, `retryCount` increments while staying in `Error`, `currentStageIndex` bumps).
- Restore `ConfigMap` updates (these still trigger `plan.updated` for view refresh, not user notifications).
- Connector `LastProbeTime` / `LastValidated` refreshes when readiness did not change, or transitions to `ReasonNotInUse`.
- Routine spec edits on plans/exceptions/connectors that do not change lifecycle phase, `spec.suspend`, or control annotations.

---

## 3. Backend Architecture (`hibernator-api`)

### 3.1 `ActivityStore` Interface & Backends
Add `internal/api/server/activity_store.go`, following the exact backend abstraction pattern of `ViewCache` (`cache.go`) and `StreamBus` (`stream.go`).

```go
const (
    defaultActivityCapacity  = 200
    defaultActivityDedupeTTL = 60 * time.Second
    defaultActivityValkeyTTL = 7 * 24 * time.Hour
)

type ActivityStore interface {
    // Record persists ev if dedupeKey has not been seen within the dedupe window.
    // Returns inserted=true when newly stored (caller should publish to StreamBus).
    Record(ctx context.Context, ev v1.ActivityEvent, dedupeKey string) (inserted bool, err error)

    // Seed populates initial events only if the store is currently empty.
    // Seeded events are never broadcast over SSE.
    Seed(ctx context.Context, events []v1.ActivityEvent) error

    // List returns all retained events in newest-first order (up to capacity).
    List(ctx context.Context) ([]v1.ActivityEvent, error)

    // Capacity returns the configured maximum retention count.
    Capacity() int

    Enabled() bool
    Close() error
}
```

#### Backend 1: `MemoryActivityStore` (Default / Fallback)
- Used when `--valkey-addr` is empty or Valkey fails at startup (matching `fallbackAPIBackends()` in `cmd/controller/app/app.go`).
- Thread-safe (`sync.RWMutex`) ring buffer holding up to `capacity` (`200`) `v1.ActivityEvent` items.
- In-memory `dedupe map[string]time.Time` pruned opportunistically on `Record` (entries older than `60s` evicted).
- `Seed`: acquires write lock; no-op if buffer is non-empty; otherwise inserts sorted events (oldest → newest so `List` returns newest first).

#### Backend 2: `ValkeyActivityStore` (Multi-Replica Shared Store)
- Wired in `cmd/controller/app/app.go` sharing the existing `valkey.Client` constructed by `initAPIBackends` (zero extra TCP connections or flags required).
- **Valkey keys** (matching `hibernator:*` namespace in `cache.go` and `stream.go`):
  - `hibernator:activity:events` — Valkey `LIST` storing JSON-encoded `v1.ActivityEvent` items, newest at index `0`.
  - `hibernator:activity:dedupe:<hex-sha256>` — short-lived dedupe sentinel (`SET ... 1 NX EX 60`).
  - `hibernator:activity:seed-lock` — short-lived startup lock (`SET ... 1 NX EX 30`) so only one replica seeds an empty Valkey instance.
- **`Record` flow:**
  1. `SET hibernator:activity:dedupe:<hash> 1 NX EX 60`. If nil (`!ok`), another replica or the API write handler already recorded this exact transition → return `(false, nil)`.
  2. `LPUSH hibernator:activity:events <json>`, `LTRIM hibernator:activity:events 0 (capacity-1)`, `EXPIRE hibernator:activity:events 604800` (7d).
  3. Return `(true, nil)`.
- **`List` flow:**
  - `LRANGE hibernator:activity:events 0 (capacity-1)` → unmarshal into `[]v1.ActivityEvent`.
- **Resilience:** Valkey errors during `Record` are logged and never fail the triggering Kubernetes mutation or informer handler. If `List` fails with a Valkey error, `GET /api/v1/activity` returns `503 service_unavailable` (consistent with degraded-backend handling, while the rest of the console remains unaffected).

### 3.2 Deduplication & Actor Attribution Across API + Informers
API-initiated writes know `principal.Subject`, whereas informer callbacks observe Kubernetes objects without UI user identity. To provide actor attribution **without** mutating CRD specs/annotations (preserving GitOps coexistence D10) and **without** emitting duplicate entries across multiple API replicas:

- Every event uses a deterministic `dedupeKey`:
  - **Update / phase / state / action transitions:** `<kind>|<resourceKind>|<namespace>/<name>|<newResourceVersion>`
  - **Creates:** `<kind>|<resourceKind>|<namespace>/<name>|<uid>`
  - **Deletes:** `<kind>|<resourceKind>|<namespace>/<name>|<uid>`
- **Order of operations for API write handlers** (`RunPlanAction`, `CreatePlan`, `DeletePlan`, `CreateException`, `DeleteException`, `CreateConnector`, `DeleteConnector`):
  1. Perform Kubernetes API mutation (`Create` / `Patch` / `Delete`). The returned object carries the exact `UID` and new `ResourceVersion`.
  2. Build the `ActivityEvent` with `Actor: optString(principal.Subject)` and call `s.recordActivity(ctx, ev, dedupeKey)` (which calls `ActivityStore.Record` and, if inserted, publishes to `StreamBus`).
  3. Milliseconds later, every controller replica's informer receives the watch event with the same `UID` / `ResourceVersion`, computes the identical `dedupeKey`, sees it already recorded in `ActivityStore`, and skips recording/broadcasting.
- **External writes** (`kubectl`, `kubectl-hibernator`, GitOps, controller schedule transitions):
  - No API write handler ran, so the first replica whose informer wins `ActivityStore.Record` records the event with `Actor: nil` and broadcasts it once via `StreamBus`.

### 3.3 Cold-Start Seeding (Post Informer Sync)
In `SetupInformerWatchers` (`internal/api/server/watch.go`), inside the existing post-sync goroutine (`cache.WaitFor(ctx, "", synced...)`), run a one-time `seedActivityStore(ctx, client, store, now)` pass:
- Calls `store.Seed(ctx, candidates)` which is a **no-op if the store already has events** (so rolling restarts with Valkey preserve live history untouched).
- Builds bounded recent candidates from the informer cache (filtered to events within the last 7 days, capped to `store.Capacity()`):
  1. **`HibernatePlan`**:
     - Recent completed shutdown/wakeup entries from `status.executionHistory` (up to the last 2 cycles per plan) using `FinishedAt` (or `StartedAt`).
     - Current `Error` state (`plan.failed`) if `status.phase == Error` and `status.lastTransitionTime` is newer than the latest history entry.
     - Current `Suspended` state if `status.phase == Suspended` and `status.lastTransitionTime != nil`.
  2. **`ScheduleException`**:
     - Latest state timestamp (`AppliedAt` for `Active`, `ExpiredAt` for `Expired`, `DetachedAt` for `Detached`).
  3. **`CloudProvider` & `K8SCluster`**:
     - Currently degraded connectors (`!status.ready` with `Ready=False` and reason not `NotInUse`/`Unverified`) using `Ready` condition's `LastTransitionTime`.
- Sorts candidates chronologically by `Timestamp` (oldest → newest), trims to `store.Capacity()`, assigns stable IDs (`seed:<sha256-prefix>`), and calls `store.Seed(...)` **without** publishing to `StreamBus`.

### 3.4 SSE Integration & Multi-Replica Fan-Out
Reuse the existing `/api/v1/stream/events` SSE stream rather than opening a second persistent browser connection:
- Add `activity` to `FleetStreamEventType` in `api/openapi/v1/openapi.yaml`.
- Add optional `activity: ActivityEvent` field to `FleetStreamEvent`.
- When `ActivityStore.Record` returns `inserted == true`, publish:
  ```go
  v1.FleetStreamEvent{
      Type:         v1.FleetStreamEventTypeActivity,
      ResourceKind: &ev.ResourceKind,
      Namespace:    &ev.Namespace,
      Name:         &ev.Name,
      Timestamp:    ev.Timestamp,
      Activity:     &ev,
  }
  ```
- `Server.shouldDeliverFleetEvent` already inspects `ev.ResourceKind`, `ev.Namespace`, `ev.Name`, and `filterNS`, enforcing `s.enforcer.Enforce(principal, fleetEventResource(kind), auth.ActionGet, ns+"/"+name)`—so activity events over SSE automatically respect namespace and per-object Casbin policies!
- Update `ValkeyStreamBus.isRepeatedChange` so `FleetStreamEventTypeActivity` deduplicates on `ev.Activity.Id` (defense in depth alongside `ActivityStore` `SET NX`).

---

## 4. OpenAPI & Authorization Contract

### 4.1 New Endpoint: `GET /api/v1/activity`
Added to `api/openapi/v1/openapi.yaml` (then regenerate Go server stubs via `make generate-openapi` and TS types via `npm run generate:api` in `ui/`).

**Query Parameters:**
- `namespace` (`string`, optional) — exact namespace filter
- `category` (`plan | exception | connector`, optional)
- `severity` (`info | success | warning | error`, optional)
- `since` (`string`, `date-time`, optional) — return only events with `timestamp > since` (used for SSE reconnect catch-up)
- `limit` (`integer`, optional, default `50`, min `1`, max `200`)

**Response (`200 OK` — `ActivityResponse`):**
```yaml
ActivityResponse:
  type: object
  required: [generatedAt, items, hasMore, retentionCapacity]
  properties:
    generatedAt:
      type: string
      format: date-time
    items:
      type: array
      items:
        $ref: '#/components/schemas/ActivityEvent'
    hasMore:
      type: boolean
    retentionCapacity:
      type: integer
```

**`ActivityEvent` Schema:**
```yaml
ActivityCategory:
  type: string
  enum: [plan, exception, connector]

ActivitySeverity:
  type: string
  enum: [info, success, warning, error]

ActivityEventKind:
  type: string
  enum:
    - plan.created
    - plan.deleted
    - plan.phase_changed
    - plan.failed
    - plan.recovered
    - plan.action
    - exception.created
    - exception.deleted
    - exception.state_changed
    - connector.created
    - connector.deleted
    - connector.degraded
    - connector.recovered

ActivityEvent:
  type: object
  required: [id, timestamp, category, kind, severity, resourceKind, namespace, name, title]
  properties:
    id:
      type: string
    timestamp:
      type: string
      format: date-time
    category:
      $ref: '#/components/schemas/ActivityCategory'
    kind:
      $ref: '#/components/schemas/ActivityEventKind'
    severity:
      $ref: '#/components/schemas/ActivitySeverity'
    resourceKind:
      $ref: '#/components/schemas/FleetStreamResourceKind'
    namespace:
      type: string
    name:
      type: string
    title:
      type: string
    detail:
      type: string
    actor:
      type: string
    phase:
      $ref: '#/components/schemas/PlanPhase'
    previousPhase:
      $ref: '#/components/schemas/PlanPhase'
    operation:
      type: string
    trigger:
      type: string
```

### 4.2 Casbin Route Classification & Per-Item Filtering
- In `internal/api/auth/route.go`, add:
  ```go
  route(http.MethodGet, "/activity", collection(ResourceStatusBoard, ActionGet)),
  ```
  This matches `/stream/events` so **no Casbin RBAC ConfigMap changes are required** for existing deployments.
- Inside `Server.ListActivity`, **every item** retrieved from `ActivityStore.List(ctx)` is filtered through the exact same `fleetEventResource(ev.ResourceKind)` + `s.enforcer.Enforce(principal, resource, auth.ActionGet, ev.Namespace+"/"+ev.Name)` check before applying query filters and `limit`.
- BFF proxy (`ui/src/app/api/v1/[...path]/route.ts`) already forwards all `/api/v1/*` requests generically, so no new BFF proxy route is needed.

---

## 5. Web UI Design (`hibernator-ui`)

### 5.1 Design Identity & Visual Restraint
Follows Hibernator Console's design tokens in `ui/src/app/globals.css`:
- **Palette:** Night navy (`--night`, `--night-raised`), moonlight blue (`--accent`, `--night-accent-*`), and scarce lantern yellow (`--lantern`).
- **Badge color hierarchy** (no decorative glows or endless pulse animations):
  - `unreadCount === 0`: no badge shown.
  - Any unread `error`: `--status-error-dot` background, crisp white count.
  - Else any unread `warning`: `--lantern` background, `--lantern-ink` count (lantern signals "look here").
  - Else (`info` / `success` only): `--night-accent-bg` with `--night-accent-line` border and `--night-accent-text` count.
- **Count formatting:** exact integer `1`–`99`, capped at `99+`.

### 5.2 Data Flow & State Management

#### Isolating `FleetEventsProvider`
Extend `ui/src/components/fleet-events-context.tsx`:
- Add `"activity"` to `STREAM_EVENT_TYPES`.
- When `parsed.type === "activity"` and `parsed.activity` is present:
  - Update `sync` clock (`clock.change(Date.now())`).
  - Deliver `parsed.activity` to subscribers registered via an internal listener set (or expose `subscribeActivity(fn)` from context).
  - **Do NOT increment `revision` or overwrite `lastEvent`** — the companion `plan.updated` / `exception.updated` / `connector.updated` event already triggers view refreshes, avoiding redundant double fetches on every page.

#### `ActivityProvider` (`ui/src/components/activity-context.tsx`)
Mounted inside `DashboardShell` (receiving `principal.subject` so watermark storage is user-scoped):
1. **Initial load:** Calls `GET /api/v1/activity?limit=100` once on mount.
   - If `localStorage` has **no** watermark for `principal.subject`, initializes `lastReadAt` to `generatedAt` (or `now`) so first-time visits start with `0` unread instead of a noisy initial badge, while still showing the full recent list when clicking the bell.
   - Returning visits keep their stored `lastReadAt`, immediately showing the accurate unread count for events that happened while away.
2. **Live SSE updates:** Subscribes to `activity` events from `FleetEventsProvider`:
   - Prepends to the local list (deduplicating by `id`, capping at `200` items).
   - If `event.severity === "error" || event.severity === "warning"`, enqueues a toast notification (capped at 3 visible toasts).
3. **Reconnect catch-up:** Watches `FleetEventsProvider` reconnects (`lastEvent?.type === "reload"`):
   - Fetches `GET /api/v1/activity?since=<latestEventTimestamp>&limit=100` and merges any missed events into the list (deduplicating by `id`, without triggering retroactive toasts).
4. **Cross-tab watermark sync:**
   - Storage key: `hibernator.activity.watermark.v1:<principal.subject>`
   - Value shape: `{ lastReadAt: string; readIds: string[] }` (where `readIds` stores up to 50 individually clicked event IDs newer than `lastReadAt`, cleared whenever `markAllRead()` advances `lastReadAt`).
   - An event is unread iff `Date.parse(ev.timestamp) > Date.parse(lastReadAt) && !readIds.includes(ev.id)`.
   - Listens to `window.addEventListener("storage", ...)` so "Mark all read" in one tab clears unread badges across all open tabs immediately.

### 5.3 Topbar Notification Bell & Feed Popover (`ui/src/components/activity-bell.tsx`)
Placed inside `.topbar__controls` in `ui/src/components/dashboard-shell.tsx`:
```
[Time switcher]  [SyncIndicator]  [ActivityBell]  [UserIdentityBadge]  [SignOutButton]
```

#### Bell Trigger
- Outline bell icon button matching `.sync-indicator__badge` / topbar button height and border tokens.
- `aria-label="Activity notifications"` (plus dynamic unread summary for screen readers, e.g., `"Activity notifications, 3 unread"`), `aria-expanded={open}`, `aria-haspopup="dialog"`, `aria-controls={popoverId}`.
- Click toggles the popover; `Escape` or outside click closes it and returns focus to the trigger.

#### Popover / Drawer Panel
- **Desktop (`>= 640px`):** Right-aligned dropdown panel (`width: min(26rem, calc(100vw - 2rem))`, `max-height: min(72vh, 36rem)`), styled with `--bg-elevated` / `--border-subtle` surface tokens (adapting cleanly to light and dark themes) and subtle elevation shadow (`0 12px 32px rgba(15, 27, 45, 0.22)`).
- **Mobile (`< 640px`):** Full-width sheet anchored below `.topbar` so rows remain readable without horizontal overflow.
- **Structure:**
  1. **Header:** `"Recent activity"` heading, unread counter pill (when `> 0`), and `"Mark all read"` button.
  2. **Filter row:**
     - Category tabs: `All` · `Plans` · `Exceptions` · `Connectors`
     - Toggle chip: `Alerts only` (filters to `warning` + `error`)
  3. **Scrollable list of rows:**
     - **Severity dot** (matte `--status-error-dot`, `--status-warning-dot`, `--status-active-dot`, `--status-neutral-dot`).
     - **Unread treatment:** subtle `--accent-soft` row highlight (or `--status-error-bg` tint for unread errors) + bold title.
     - **Content:**
       - Headline (`ev.title`)
       - Optional detail (`ev.detail`, 2-line clamp)
       - Meta line: `namespace/name` monospace token · optional `by <actor>` · relative time + `TimezoneTimestamp` tooltip honoring the global `Time` selector.
     - **Click behavior:**
       - Marks the clicked event read (adds to `readIds`) and closes the popover.
       - Navigates via `<AppLink>` to the real destination:
         - `HibernatePlan` → `/plans/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`
         - `CloudProvider` / `K8SCluster` → `/connectors/${encodeURIComponent(kind)}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`
         - `ScheduleException` → `/exceptions?namespace=${encodeURIComponent(ns)}&search=${encodeURIComponent(name)}` (small enhancement in `ui/src/app/(dashboard)/exceptions/page.tsx` to initialize `namespace` and `search` filters from URL query params on mount)
       - **Deleted resources** (`*.deleted`): rendered as a non-link row with a subtle `Deleted` tag so there are zero dead links.
  4. **Honest States:**
     - **Loading:** `"Loading recent activity…"`
     - **Empty (unfiltered):** `"No recent activity yet. Plan transitions, exception changes, and connector health updates will appear here as they happen."`
     - **Empty (filtered):** `"No activity matches these filters."` + `"Reset filters"` button.
     - **Error:** `"Could not load recent activity."` + `"Retry"` button.
  5. **Footer:** `"Retention: last 200 fleet events"` (from `retentionCapacity`) + subtle warning if SSE status is `reconnecting` / `error`.

### 5.4 High-Severity Toast Stack (`ui/src/components/activity-toasts.tsx`)
- Rendered inside `ActivityProvider` at bottom-right (`position: fixed; bottom: 1.25rem; right: 1.25rem; z-index: 40; width: min(24rem, calc(100vw - 2rem))`).
- `role="region" aria-label="Critical activity alerts"`, individual toasts use `role="alert"` (`error`) or `role="status"` (`warning`).
- **Triggers ONLY on live SSE `activity` events** with `severity === "error" || severity === "warning"`.
- **Max 3 visible toasts** at once; if a 4th arrives, the oldest toast drops out of the stack (while remaining in the Activity Bell feed as unread).
- **Dismissal:**
  - `warning`: auto-dismisses after `10s`, timer pauses on `pointerenter` or `focusin`.
  - `error`: persists until the user clicks `Dismiss` or navigates to the resource.
- **Contents:** Severity indicator, `title`, truncated `detail`, `namespace/name`, `"View"` link (for non-deleted resources, navigates + marks read + dismisses), and `"Dismiss"` button (`×`).
- **Motion:** Crisp short enter transition (`150ms ease-out`), disabled cleanly under `@media (prefers-reduced-motion: reduce)`.

---

## 6. Verification & Testing Plan

### Backend (Go — `go test ./internal/api/...`)
1. **Semantic Diff Unit Tests (`activity_diff_test.go`):**
   - Verify every event kind in §2.2 emits the expected `category`, `kind`, `severity`, `title`, `detail`, and `dedupeKey`.
   - Verify every noise exclusion in §2.3 (resyncs, same-phase execution ticks, `NotInUse` connectors, ConfigMap updates) emits zero events.
2. **Store Tests (`activity_store_test.go`):**
   - `MemoryActivityStore`: ring-buffer wrap-around at capacity, newest-first ordering, dedupe window hit/expiry, `Seed` idempotency when non-empty.
   - `ValkeyActivityStore`: test against `miniredis` / mock Valkey client (matching existing Valkey test conventions in `internal/api/server/`) covering `SET NX` multi-replica dedupe, `LPUSH`/`LTRIM` capacity bound, and `seed-lock` behavior.
3. **Seeding Tests (`activity_seed_test.go`):**
   - Cold-start seed from `HibernatePlan.status.executionHistory`, active `Error`/`Suspended` plans, `ScheduleException` states, and degraded connectors; verify 7-day cutoff and chronological ordering.
4. **API & RBAC Tests (`activity_test.go`, `authz_audit_test.go`):**
   - `GET /api/v1/activity` filters by `namespace`, `category`, `severity`, `since`, `limit`.
   - Per-item Casbin filtering ensures users with namespace-scoped or resource-scoped policies never see unauthorized plans, exceptions, or connectors (both in REST and SSE `activity` frames).
   - `VerifyPolicy` passes with `/activity` registered.
   - API write handlers (`RunPlanAction`, `Create*/Delete*`) record `actor` and deduplicate against subsequent informer updates.

### Frontend (TypeScript — `npm test` in `ui/`)
1. **Watermark Store Tests:** First-visit initialization, unread counting, individual `markRead`, `markAllRead`, `readIds` cap, cross-tab `storage` event sync, user-scoped isolation.
2. **Activity Feed & Bell Tests:** Unread badge color priority (`error` > `warning` > `info`), `99+` formatting, category + `Alerts only` filtering, deleted-item non-link rendering, `Escape`/outside-click accessibility, empty/error states.
3. **Toast Tests:** Only `error`/`warning` live events spawn toasts (never initial load / catch-up / `info` / `success`), max-3 stack cap, hover-pause timer for `warning`, persistent `error` dismissal.
4. **`FleetEventsProvider` Isolation Test:** Receiving an `activity` SSE event delivers to activity subscribers without bumping `revision` or overwriting `lastEvent`.

---

## 7. Files & Regeneration Touchpoints

- **Contract & Codegen:**
  - `api/openapi/v1/openapi.yaml` → regenerate `internal/api/v1/gen.go` (`make generate-openapi`) and `ui/src/lib/api/schema.d.ts` (`npm run generate:api` in `ui/`).
- **Backend (`internal/api/`, `cmd/controller/app/`):**
  - `internal/api/auth/route.go` (route policy for `GET /activity`)
  - `internal/api/server/activity_store.go` (`ActivityStore`, `MemoryActivityStore`, `ValkeyActivityStore`)
  - `internal/api/server/activity_diff.go` (semantic diffs + cold-start seeder + `dedupeKey` builder)
  - `internal/api/server/activity.go` (`ListActivity` handler + `recordActivity` helper)
  - `internal/api/server/watch.go`, `stream.go`, `server.go`, `plans.go`, `plan_actions.go`, `exceptions.go`, `connectors.go`
  - `cmd/controller/app/app.go` (wire `ActivityStore` in `initAPIBackends` & pass to `Server` + `SetupInformerWatchers`)
- **Frontend (`ui/src/`):**
  - `ui/src/lib/api/types.ts`, `ui/src/lib/api/client.ts`
  - `ui/src/lib/views/activity.ts` (watermark storage, href builder, filter helpers)
  - `ui/src/components/fleet-events-context.tsx`
  - `ui/src/components/activity-context.tsx`
  - `ui/src/components/activity-bell.tsx`
  - `ui/src/components/activity-toasts.tsx`
  - `ui/src/components/dashboard-shell.tsx`
  - `ui/src/app/(dashboard)/exceptions/page.tsx` (initialize filters from `?namespace=&search=`)
  - `ui/src/app/globals.css`
- **Docs:**
  - `website/docs/user-guides/web-ui.md` (document Activity Bell, high-severity toasts, and Valkey-shared retention)
  - `website/docs/reference/rest-api.md` (document `GET /api/v1/activity` and `activity` SSE frame)
