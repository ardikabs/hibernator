# Web UI

The Web UI shows the whole fleet of `HibernatePlan` and `ScheduleException` resources in a browser, and lets people create, edit and watch them without `kubectl`. It is optional and off by default.

Two components make it up:

| Component | What it does | Where it runs |
|-----------|--------------|---------------|
| `hibernator-api` | Versioned REST and SSE API. It authenticates every caller, enforces access control and reads or writes the Hibernator resources. | Inside the controller pods, enabled with `--enable-api-server`. |
| `hibernator-ui` | Next.js app that serves the pages, handles the GitHub or GitLab sign-in (or trusts an [auth proxy](#delegating-sign-in-to-an-auth-proxy)) and relays API calls and live updates to the browser. | Its own Deployment. |

`hibernator-ui` holds no permission logic. Every access decision is made by `hibernator-api`, against the policy described in [Access Control](#access-control).

## What You Can Do

| Page | Purpose |
|------|---------|
| **Status board** (home) | Every plan with its phase, next event and active exceptions. Filter by namespace, phase, team, environment, connector or executor, and group by namespace, team, environment or phase. Each row has an **Actions** menu (see [Plan Actions](#plan-actions)). With no plans yet, it points to the next setup step: a connector, then a plan. |
| **Connectors** | Every `CloudProvider` and `K8SCluster` with its probe result, executor access and how many objects use it. Create, edit and delete connectors. |
| **Plan detail** | Targets, execution history, a dependency graph, wakeup readiness, restore data, referenced exceptions and the plan YAML, with the same **Actions** menu in the header. A running execution streams its logs live: in the execution history, its name links to the log viewer. Restore data lists, per target, the resources saved at hibernation and the state each one returns to at wakeup, the same data as `kubectl hibernator restore list` and `restore inspect`. **Open explorer** on that panel leads to the [Restore Data explorer](#restore-data-explorer). |
| **Create and edit plans** | Forms for `HibernatePlan` and `ScheduleException`. |
| **Exceptions** | All `ScheduleException` resources, filtered by plan, state and type. The exception name opens it; **Delete** (with a confirm step) is in the Action column for exceptions you may delete. |
| **Upcoming** | A chronological feed of the next hibernate and wakeup events across plans. |
| **Timeline** | A Gantt-style projection of each plan's schedule over a chosen range, with exceptions applied. |
| **Audit Trail** | Cluster-wide log of writes and authorization denials across both the Web Console / API and direct Kubernetes API calls, with filtering and CSV/JSON export. Shown only to users with `audit get` (`role:auditor` or `role:admin`). |

Times show the plan's own time zone and your browser's side by side. A switch in the header shows only one of them.

The status board also shows an **Est. monthly savings** figure for the fleet, and each plan's detail page has an **Estimated Savings Opportunity** panel with its hourly, weekly and monthly savings. They are best-effort estimates built from AWS list prices; see [Cost Projection](../concepts/cost-projection.md) for how they are calculated and what the controller needs to download.

The pages update on their own. A change to any plan, exception or connector, whoever made it (UI, `kubectl` or GitOps), reaches open pages within a moment. If the connection drops, the pages reload when it comes back. The badge in the top bar reads **Live**, with a lit lantern, while the console is connected. Hover over it, or tab to it, to see when the console last synced with the controller, a countdown to the next check-in (every 15 seconds by default), and the connection state. It reads **Reconnecting…** or **Offline** when the connection is lost, and the details then show the time of the last sync.

### Activity Notifications

The notification bell in the top bar, next to the **Live** badge, keeps a rolling feed of recent fleet transitions across `HibernatePlan`, `ScheduleException`, `CloudProvider` and `K8SCluster` resources. New events stream over the same SSE connection that drives live page updates.

**What is tracked.** Only meaningful state and intent transitions create an event:

| Resource | Tracked events | Severity |
|----------|----------------|----------|
| `HibernatePlan` | Created or deleted; phase transitions into `Hibernating`, `WakingUp` or `Suspended`; manual actions (`suspend`, `resume`, `override`, `cancel-override`, `restart`, `retry`, `revert`, `spec.suspend` toggles, or control annotations from `kubectl` or GitOps) | `info` |
| `HibernatePlan` | Completed cycle transitions (`Hibernating` to `Hibernated`, `WakingUp` to `Active`) or recovery out of `Error` | `success` |
| `HibernatePlan` | Phase transitions into `Error` | `error` |
| `ScheduleException` | Created or deleted; state transitions to `Active` or `Expired` | `info` |
| `ScheduleException` | State transition to `Detached` (target plan no longer exists) | `warning` |
| `CloudProvider`, `K8SCluster` | Created or deleted | `info` |
| `CloudProvider`, `K8SCluster` | Readiness drops to Not Ready (excluding `NotInUse` and `Unverified`) | `warning` |
| `CloudProvider`, `K8SCluster` | Readiness recovers to Ready | `success` |

Informer resyncs, initial list replays, intra-phase execution progress ticks (per-target status updates, `retryCount` increments while staying in `Error`, stage index advances), restore ConfigMap updates, connector probe timestamp refreshes without a readiness change, and routine spec edits that do not change lifecycle phase, `spec.suspend` or control annotations are suppressed.

**Notification bell and feed.** When unread events exist, the bell displays an exact count from `1` to `99` (capped at `99+`). The badge color reflects the highest unread severity: `error` takes precedence over `warning`, which takes precedence over `info` and `success`. Clicking the bell opens the **Recent activity** panel, with category tabs (**All**, **Plans**, **Exceptions**, **Connectors**), an **Alerts only** toggle (limited to `warning` and `error`), and **Mark all read**. Clicking an item marks it read and opens the resource: plan detail, connector detail, or the Exceptions list filtered to that exception. Deleted resources render as non-link rows tagged **Deleted**.

**Quiet live toasts.** Only live `error` and `warning` events received over SSE open a toast in the bottom-right corner. Routine `info` and `success` events, initial feed loads, and reconnect catch-ups never open toasts. At most 3 toasts show at once; if another arrives, the oldest leaves the stack while remaining unread in the bell feed. `error` toasts stay open until dismissed or opened; `warning` toasts dismiss automatically after 10 seconds and pause when hovered or focused.

**Read state.** Unread tracking is stored in browser `localStorage`, scoped to the signed-in user (`principal.subject`) and synchronized across open tabs of the same browser. A first visit initializes the watermark so existing history starts at `0` unread while remaining visible inside the panel. Returning visits count every event newer than the saved watermark.

**Retention and Valkey.** Without Valkey, each controller replica keeps an in-memory ring buffer of the last 200 fleet events. On cold start, after informers sync, an empty store seeds itself from recent CRD state within the last 7 days: recent `HibernatePlan` `executionHistory` entries, plans currently in `Error` or `Suspended`, `ScheduleException` state timestamps, and currently degraded connectors. When Valkey is configured (`valkey.deployment.enabled`, `valkey.existingSecret`, or `valkey.addr`), `hibernator-api` automatically backs the feed with Valkey over the existing controller connection: events are shared across replicas with a 7-day retention window (capped at 200 events), deduplicated across replicas, and carry actor attribution for writes made through the API without mutating CRD specs or annotations. Cold-start seeding skips a non-empty Valkey store so rolling restarts preserve live history.

!!! note
    Activity notifications are a bounded operational feed, not a durable audit log. Use the [Audit Trail](#audit-trail) for security and governance auditing across the Web Console and direct Kubernetes API writes, and `HibernateNotification` for external alerting to Slack, Telegram or webhooks.

### Audit Trail

The **Audit Trail** page (`/audit`) provides a unified, cluster-wide log of who changed what, through which channel, and whether any request was denied or failed.

**Dual-source capture.** Every entry carries a `source` identifying where the request originated, without duplicating writes or recording controller reconciliation noise:

| Source | What is captured | Actor attribution |
|--------|------------------|-------------------|
| `api` (Web Console / `hibernator-api`) | Every mutating operation (`plan.create`, `plan.update`, `plan.delete`, plan actions such as `plan.suspend`/`plan.override`/`plan.revert`, `exception.*`, `connector.*`, `restore.update`) and every `403 Forbidden` authorization denial (including denied read attempts). Routine successful `GET` requests are not logged. | Authenticated end-user `principal.subject`, `actorEmail`, and `actorGroups` (or `sa:<namespace>/<name>` for direct ServiceAccount callers). |
| `kubernetes` (Direct `kube-apiserver`) | Every non-dry-run `CREATE`, `UPDATE`, and `DELETE` — both allowed and webhook-rejected — across all five Hibernator CRDs (`HibernatePlan`, `ScheduleException`, `CloudProvider`, `K8SCluster`, `HibernateNotification`), captured by Hibernator's validating admission webhook (`sideEffects: NoneOnDryRun`). | Authoritative Kubernetes `AdmissionRequest.UserInfo` (`Username` and `Groups`), covering `kubectl`, `kubectl-hibernator`, Argo CD, Flux, and CI ServiceAccounts. |

Dry-run admission requests and writes made by the controller's own ServiceAccount (`CONTROLLER_SERVICE_ACCOUNT`) are skipped by the webhook hook. As a result, writes initiated from the Web Console or `hibernator-api` are recorded once under `source: api` with the real end-user identity, and internal controller reconciliation loops never pollute the audit log.

**Dedicated access control.** Viewing and exporting the Audit Trail requires the cluster-wide Casbin permission `audit get` on `*/*`:

- Excluded from `role:readonly` by default: read-only users do not see **Audit Trail** in the navigation bar, and direct navigation to `/audit` or calls to `/api/v1/audit` and `/api/v1/audit/export` answer `403 Forbidden` (which is itself logged as a denied audit event).
- Automatically granted to `role:admin` (`*, *, */*`) and to the built-in `role:auditor` (`p, role:auditor, audit, get, */*, allow`).

**Storage, retention, and export.** When Valkey is configured (`valkey.deployment.enabled`, `valkey.existingSecret`, or `valkey.addr`), entries are stored in `hibernator:audit:entries` (shared across controller replicas, capped at `10,000` entries with a `30`-day TTL). Without Valkey — or if Valkey is unreachable — each replica falls back to a local `1,000`-entry in-memory ring buffer that resets on pod restart. The page header displays the active backend, capacity, retention window, and whether admission webhook capture is active. Filter entries by search text, source, outcome (`allowed`, `denied`, `failed`), resource kind, namespace, or time range, and download the matching set as JSON or spreadsheet-safe CSV (`GET /api/v1/audit/export`).

### Wakeup Readiness

The plan detail page reports whether a wakeup is likely to work, based on the restore data captured at shutdown and the health of the connectors the targets use.

| Status | Meaning |
|--------|---------|
| `Ready` | Restore data is present, current and non-empty, with nothing excluded. |
| `Degraded` | Restore data is partial, stale or empty, or some resources were excluded. |
| `Unknown` | Restore data is missing or unreadable. |

### Connectors

Every executor except `noop` reaches its resources through a connector: a `CloudProvider` (an AWS account) or a `K8SCluster` (EKS, GKE or any Kubernetes API server). The Connectors page lists them with the controller's latest probe: whether the connector is ready, the probe message, when it last ran, and which executors its credentials allow. A connector no active plan uses may show **Not probed**, because the controller only probes connectors in use unless `operator.connector.probeUnreferenced` is set.

The connector form shows only the fields for the kind and type you pick, with a YAML preview, and puts new connectors in `hibernator-system` unless you choose another namespace.

| Kind | Type | Needs |
|------|------|-------|
| `CloudProvider` | AWS | Account ID and region, an optional role to assume, and IRSA, an access-keys Secret or both |
| `K8SCluster` | EKS | Cluster name, region and the `CloudProvider` whose credentials reach it |
| `K8SCluster` | GKE | Cluster name, project and location |
| `K8SCluster` | Any Kubernetes | A kubeconfig Secret, or in-cluster access |

**Credentials stay in Secrets.** The form asks for a Secret's name, never its contents. The Secret must be in the connector's namespace (see [Cross-namespace references](#cross-namespace-references)), and `hibernator-api` never reads, writes or returns a Secret. Create the Secret with `kubectl` or your secrets tooling (External Secrets, Sealed Secrets) before or after the connector; the probe reports it missing until it exists.

**Deleting a connector in use is refused.** The detail page lists the plans, and for a `CloudProvider` the `K8SCluster`s, that reference the connector, with links. Delete stays disabled while that list is not empty, and the API answers `409 connector_in_use` if a plan started using it after the page loaded. Objects in namespaces you cannot read are counted but not named. If the API cannot check what references the connector, the page shows **Usage unavailable**, the list shows the same in its **Used by** column, and Delete stays disabled until a reload can check again. The check covers the UI and the API only: `kubectl delete` and a GitOps prune are not blocked.

Connectors follow the same ownership rules as plans: one managed by Argo CD or Flux is read-only.

### Target Parameters

Each plan target names an executor type, and each type takes its own parameters. The **Executor Type** field lists every executor with what it acts on. Opening it shows them all, even when it already holds one, and typing filters the list. An executor that needs the other connector kind is marked, for example *Needs a K8SCluster connector*.

The **Parameters** form is built from the executor's parameter schema, which comes from the same Go types the controller uses:

- Ways of selecting resources that rule each other out are one choice. For RDS that's a tag selector, instance or cluster IDs, or everything in the account. Switching clears the fields of the other options.
- Label and tag selectors have rows for exact matches and rows for expressions, with an operator picker.
- Deprecated fields, such as RDS `tags`, stay hidden unless **Show deprecated fields** is on or the target already uses them.
- As you type, the form asks `hibernator-api` to check the parameters with the admission webhook's validators. Problems appear next to the field and in a summary under the form. Errors block saving. Warnings, such as an unknown field, don't.

**Raw JSON** switches to the parameters as text, and back. Keys the form doesn't know are kept and listed under the form, never dropped. The form stays in raw JSON when a value doesn't fit it, such as a number where it expects text, when the executor type is unknown, or when the executor list can't be loaded. Exception target overrides use the same form, for the executor of the target you pick.

### Plans Managed by GitOps

The UI only edits or deletes a plan, exception or connector that it can safely own:

| Ownership | Marker | Edit and delete |
|-----------|--------|-----------------|
| `hibernator` | Label `app.kubernetes.io/managed-by: hibernator`, set on everything created through the UI | Allowed |
| `naked` | No GitOps marker, for example created with `kubectl` or `kubectl-hibernator` | Allowed |
| `gitops` | Argo CD (`argocd.argoproj.io/instance` label or `argocd.argoproj.io/tracking-id` annotation) or Flux (`kustomize.toolkit.fluxcd.io/name`, `helm.toolkit.fluxcd.io/name`) | Read-only, the API answers `409 gitops_managed` |

A GitOps controller would revert a UI edit, so the UI refuses it. Creating a separate `ScheduleException` for a GitOps-managed plan is still allowed (see [Schedule Exceptions](schedule-exceptions.md)), and so are [plan actions](#plan-actions), which only set control annotations.

### Plan Actions

The **Actions** menu on each status board row and in the plan detail header runs the manual actions of `kubectl hibernator`. It lists only the actions that fit the plan's current state and that you are allowed to run. Each opens a short confirm dialog; the result shows in a banner, and the plan refreshes as soon as the controller picks the change up.

| Action | Offered when | What it does | CLI equivalent |
|--------|--------------|--------------|----------------|
| **Suspend** | Not suspended through `spec.suspend` | Holds the plan until a deadline: 1, 4 or 8 hours, until the next scheduled wakeup, or a time you pick. An optional reason is recorded. On an already suspended plan it reads **Adjust suspension** and can move the deadline earlier or later. | `suspend --until` |
| **Resume now** | Suspended by the UI or the `suspend-until` annotation | Ends the suspension early. | `resume` |
| **Override schedule** | Active or Hibernated, no override | Forces the plan to hibernate or wake up, until a time you pick or until someone ends it. Optionally starts a fresh cycle. | `override --to` |
| **End override** | An override is active | Hands control back to the schedule. | `override --disable` |
| **Restart last operation** | Active or Hibernated, after at least one cycle | Re-runs the last hibernation or wakeup on every target. Optionally starts a fresh cycle. | `restart` |
| **Retry** | Error | Retries the failed operation now. | `retry` |
| **Revert** | Error, Hibernating, or annotation-only Suspended (at Hibernating) | Stops remaining hibernation stages (draining running targets if Hibernating), clears annotation suspension if Suspended, and wakes targets that hibernated. | `revert` |

Times you type are read in the plan's time zone, or in your browser's when the header switch is set to local time.

**Actions only set annotations.** Each action writes the plan's control annotations (`suspend-until`, `override-action`, `restart`, `retry-now`, `revert` and their companions) and never its `spec`. That is why actions also work on plans managed by GitOps: those annotations are not part of the manifest in Git, so Argo CD and Flux leave them alone. In particular, **Suspend** uses [annotation-only suspension](plan-suspension.md#annotation-only-suspension-gitops-friendly): it always has a deadline and the controller resumes the plan on its own at that time.

A plan suspended through `spec.suspend: true` is left to its spec: the menu offers nothing for it, and the API answers `409 suspended_in_spec`. Resume it by editing the plan, or in Git when it is GitOps-managed. An action that does not fit the plan's state (for example **Retry** on a plan that is no longer in Error) is refused with `409 action_not_applicable`, and a combination the admission webhook forbids (for example a restart while an override is active) with `400 validation_failed`.

### Restore Data explorer

Hibernation saves each target's state in a ConfigMap, `hibernator-restore-<plan>`, with one entry per target, and wakeup restores from it. Left alone it needs no care. The explorer is for the rare case where the saved data is wrong before the next wakeup, for example a resource that should have been left out of the wakeup. Open it with **Open explorer** on the plan's Restore Data panel, or at `/plans/<namespace>/<name>/restore`. A resource ID in the panel opens that resource.

The left pane lists the plan's targets in plan order, each with its executor, resource count and **Restored** when a wakeup already used it, and expands to its resources. Search matches resource IDs, and the filter shows all, excluded, stale or not-live resources. The selected target and resource are in the URL, so a link can be shared. Selecting a target shows its executor, entry version, cycle, capture time and counts. Selecting a resource shows its badges, times and saved state as formatted JSON, with a **Copy JSON** button. A target the plan defines but that has no entry yet says so; entries for targets no longer in the plan are listed as **Not in the plan** and only offer **Export** and **Remove from restore data**.

| Badge | Meaning |
|-------|---------|
| **Live** / **Not live** | Whether the state was captured while the resource was running. Not live means it was captured after the resource was already down, so it may not describe how it ran. |
| **Excluded** | The next wakeup skips this resource. The marker clears by itself at the next full hibernation. |
| **Missed N captures** | The executor didn't report this resource in the last N hibernations, so the next wakeup doesn't restore it. It's removed after 3 missed captures. |
| **Restored** | A wakeup already used this target's entry. Changes now only matter if the plan hibernates and wakes from the same data again. |

Anyone with `restore get` can see the page and use **Export**. A user who also has `restore update` sees the changes below, under a warning that changing restore data is rarely needed: the next wakeup uses exactly what is saved, and a wrong change can leave resources down, bring them back with old settings, or put the plan into Error. Each change opens a dialog that repeats the risk for that action and offers a backup export first. Nothing applies on a single click.

| Change | Where | What it does | Confirmation |
|--------|-------|--------------|--------------|
| **Exclude from next wakeup** / **Include in next wakeup** | Resource | Sets or clears the `excluded` marker. | A dialog stating the effect. |
| **Choose resources for next wakeup** | Target | Pick the resources to restore; the rest are excluded. It saves the exclude and include changes together, like `restore prune` without `--delete`. | A summary such as "2 excluded, 1 included". |
| **Edit state** | Resource | Replaces the saved state with a JSON object. | A before and after diff to confirm. |
| **Remove from restore data** | Resource, in the **⋯** menu | Deletes the resource's saved state and status, like `restore drop`. | Type the resource ID. |
| **Export** | Target | Downloads the entry as `<plan>-<target>.json`, the same file `restore export` writes. | None. |
| **Import** | Target | Replaces the target's entry from a file, like `restore import`. The dialog lists the resource IDs added, removed and changed. | Type the target name. |

`restore init` and field-path edits (`restore patch`) stay CLI-only. Files move both ways between the console and the CLI.

A change is refused, and nothing is written, in these cases:

| Case | What you see |
|------|--------------|
| The plan is hibernating or waking up. The runner is reading or writing this data. | Buttons are disabled, with "Wait until the plan finishes hibernating or waking up." as hover text. The API answers `409 plan_busy` with the same message. |
| A runner job for the plan is still running, even though the plan has moved on. | Buttons are disabled, with "Wait until the runner job for this plan finishes." as hover text. The API answers `409 plan_busy` with the same message. |
| The data changed since you opened the page or the dialog, from the console, the CLI or a runner. | "This restore data changed since you opened it. Reload to see the latest, then try again." The dialog offers **Reload and start over**, which reopens it on the latest data. The API answers `409 restore_changed`. |
| You lack `restore update` for the plan. | The change buttons are not shown. The API answers `403`. |
| The file you import is for another target, is not a restore data export, or has no saved state ("This file has no saved state to import."). | The dialog says so. The API answers `400 validation_failed`. |

While the plan is **Active**, changes are allowed, and each dialog notes that the data is replaced at the next hibernation. A GitOps-managed plan can be changed too: the restore ConfigMap is written by the controller and is not in Git.

After a change the page shows the new data, and the page header names who last changed it in the console and when. The API writes with the controller's ServiceAccount, so each change also stamps the ConfigMap with `hibernator.ardikabs.com/restore-modified-by` and `hibernator.ardikabs.com/restore-modified-at`. The Wakeup Readiness on the plan page reflects the change.

## Enabling the Web UI

### Prerequisites

- A Valkey instance reachable from the cluster. It is required once the controller runs more than one replica, and recommended otherwise. See [Valkey](#valkey).
- A GitHub or GitLab OAuth application for sign-in.

### 1. Register an OAuth application

Register an OAuth application with your provider and set its callback URL to:

```
https://<ui-host>/api/auth/callback/github
https://<ui-host>/api/auth/callback/gitlab
```

Use the line for the provider you register. The host must match `ui.publicUrl` exactly, because the provider compares the callback URL byte for byte.

| Provider | Scopes requested | Used for |
|----------|------------------|----------|
| GitHub | `read:user user:email read:org` | Login, verified email, organization and team membership |
| GitLab | `read_user read_api` | Login, email, group membership |

You can configure both providers at once. For GitHub Enterprise Server or a self-managed GitLab, set `ui.oauth.github.baseUrl` and `ui.oauth.github.apiUrl`, or `ui.oauth.gitlab.baseUrl`.

### 2. Create the OAuth Secret

```bash
kubectl -n hibernator-system create secret generic hibernator-oauth \
  --from-literal=GITHUB_CLIENT_ID="<github-client-id>" \
  --from-literal=GITHUB_CLIENT_SECRET="<github-client-secret>"
```

For GitLab, use the keys `GITLAB_CLIENT_ID` and `GITLAB_CLIENT_SECRET`.

### 3. Install

```bash
helm upgrade --install hibernator oci://ghcr.io/ardikabs/charts/hibernator \
  -n hibernator-system --create-namespace \
  --set valkey.addr=valkey.hibernator-system.svc:6379 \
  --set apiServer.enabled=true \
  --set ui.enabled=true \
  --set ui.publicUrl=https://hibernator.example.com \
  --set ui.oauth.existingSecret=hibernator-oauth
```

No signing key is needed between the UI and the API: the chart gives the UI its own ServiceAccount and `hibernator-api` trusts it (see [Sessions and API Authentication](#sessions-and-api-authentication)). If you render the chart with `helm template` or deploy it with Argo CD, also set `ui.session.existingSecret`, as explained [below](#the-session-key).

The chart creates a Service for each component but no Ingress. Expose `hibernator-ui` (port 3000) through your own Ingress or Gateway, using the host from `ui.publicUrl`. Do not expose `hibernator-api` (port 8090): only the UI calls it.

### 4. Open the UI

Browse to `ui.publicUrl` and sign in. A user with no role binding gets the default role, which is read-only (see below).

## Sessions and API Authentication

Two separate things happen, and they use different credentials.

**The user's session.** After sign-in, `hibernator-ui` reads the user's identity and group memberships from the provider, discards the provider token immediately, and issues a short-lived signed `hibernator_token` cookie (`HttpOnly`, `SameSite=Lax`, `Secure` in production) signed with a key that only the UI knows. The cookie is verified locally by `hibernator-ui` and is never sent to `hibernator-api`.

How sessions are renewed and revoked depends on whether a session store (`ui.session.valkey`) is configured:

- **Fixed mode (default, `ui.session.valkey` unset):** One `hibernator_token` cookie valid for **15 minutes** (`900s`). Nothing renews it, there is no server-side session store, and signing out only clears the browser cookie.
- **Refresh mode (`ui.session.valkey.addr` or `ui.session.valkey.existingSecret` set):** `hibernator_token` shrinks to **5 minutes** (`300s`) and carries a session ID (`sid`). Sign-in also stores the session in Valkey/Redis (`hibernator:ui:sess:<sid>`) and sets two additional cookies: a path-scoped `hibernator_refresh` cookie (`Path=/api/auth/refresh`, `HttpOnly`, never readable by page JavaScript) and a non-secret `hibernator_session_hint` cookie (`Path=/`) so page loads know a refresh is worth trying.
  - **Single-use rotation & reuse detection:** Every refresh rotates `hibernator_refresh` to a fresh 256-bit secret (only SHA-256 hashes are stored). A **15-second grace window** lets concurrent browser tabs refreshing at the same instant both succeed without overwriting the newer cookie. Replaying an already-rotated token outside the grace window atomically revokes the entire session in Valkey/Redis.
  - **Sliding idle timeout & hard cap:** By default, a session expires after **1 day** without use (`86400s`) and never lives longer than **7 days** from sign-in (`604800s`, configurable up to 30 days / `2592000s`).
  - **Best-effort fallback vs. enforced store:** By default (`ui.session.enforceServerSession: false`), if Valkey/Redis is unreachable, active users keep working until their access cookie expires, a returning user whose access cookie expired is sent cleanly to the sign-in card, and sign-in falls back to a fixed-mode cookie (`900s` default, no `sid`). Set `ui.session.enforceServerSession: true` (`BFF_ENFORCE_SERVER_SESSION=true`) to fail closed with `503` on store outages and reject sid-less cookies.

**The UI calling the API.** Every request `hibernator-ui` makes to `hibernator-api` carries the UI's own Kubernetes ServiceAccount token as a bearer token, together with three headers that name the signed-in user: `X-Hibernator-User`, `X-Hibernator-Email` and `X-Hibernator-Groups`. The token is projected into the UI pod for the audience `hibernator-api` and rotated by the kubelet. `hibernator-api` validates it with a Kubernetes [TokenReview](https://kubernetes.io/docs/reference/access-authn-authz/authentication/#service-account-tokens), so Kubernetes does the cryptography and no key is shared between the two components.

`hibernator-api` reads those headers only when the token belongs to the *trusted UI ServiceAccount*. Headers sent by anyone else are ignored and never reach the request handlers, and a request from the trusted ServiceAccount that names no user is refused with `401`. It keeps the result of a TokenReview for up to 30 seconds, never longer than the token itself lives, and remembers a rejected token for 5 seconds.

| Setting | Default | Notes |
|---------|---------|-------|
| `ui.session.ttlSeconds` | empty (`300` in refresh mode, `900` in fixed mode / fallback) | Access cookie lifetime in seconds (max `86400`). Bounds how long a stolen or revoked access cookie stays usable. |
| `ui.session.idleTimeoutSeconds` | empty (`86400` / 1 day) | Refresh mode only. Sliding idle expiry (`>= ttlSeconds`, `<= maxAgeSeconds`). |
| `ui.session.maxAgeSeconds` | empty (`604800` / 7 days) | Refresh mode only. Absolute session cap from sign-in (max `2592000` / 30 days). |
| `ui.session.valkey.addr` / `.existingSecret` | empty (fixed mode) | Valkey/Redis address for server-side refresh sessions. Prefer `existingSecret` so credentials stay out of Helm values and Pod specs. Separate from top-level `valkey.addr`. |
| `ui.session.enforceServerSession` | `false` | Refresh mode only. `false` falls back to fixed-mode sign-in when the store is down; `true` sets `BFF_ENFORCE_SERVER_SESSION=true` to fail closed with `503` and reject sid-less cookies. |
| `ui.session.existingSecret` | empty | The cookie signing key (`BFF_SESSION_SECRET`). See [The session key](#the-session-key). |
| `ui.apiToken.expirationSeconds` | `3600` | Lifetime of the projected token, at least `600`. |
| `ui.serviceAccount.*` | created | The ServiceAccount the UI pod runs as. |
| `apiServer.auth.audience` | `hibernator-api` | The audience the token must be issued for. |
| `apiServer.auth.trustedServiceAccount.name` / `.namespace` | the UI's ServiceAccount, release namespace | Set these to trust an externally deployed UI instead. |

Group memberships are captured at sign-in and re-issued on refresh without re-querying GitHub or GitLab. A team-membership change therefore takes effect at the user's next sign-in — within `ui.session.ttlSeconds` in fixed mode, or within `ui.session.maxAgeSeconds` (default 7 days) in refresh mode.

!!! warning
    The trusted ServiceAccount can name any user, so anyone who can create tokens for it (the `serviceaccounts/token` permission) can act as anyone. Keep that permission tight, and give the UI no other use of that ServiceAccount.

The controller needs `create` on `tokenreviews`. The chart grants it when `rbac.create` is `true`.

### The session key

The chart creates a Secret named `<fullname>-ui-session` (`hibernator-ui-session` for a release named `hibernator`) holding a random key the first time you install, and keeps the same key on upgrades by reading it back from the cluster. `helm template` and Argo CD render without cluster access, so they would generate a new key on every render and sign everyone out. In those setups, create the Secret yourself:

```bash
kubectl -n hibernator-system create secret generic hibernator-ui-session \
  --from-literal=session-secret="$(openssl rand -hex 32)"
```

and set `ui.session.existingSecret=hibernator-ui-session`. The key must be at least 32 characters, and all UI replicas must share it. In fixed mode, rotating the key signs every user out; in refresh mode, users with a valid refresh cookie transparently refresh into a new access cookie signed by the new key. Anyone holding this key can mint access cookies for any user and groups, so restrict Secret read access tightly.

### Calling the API with a ServiceAccount token

Any ServiceAccount token issued for the audience `hibernator-api` is accepted. Scripts and pipelines can use one directly:

```bash
TOKEN="$(kubectl -n ci create token deployer --audience hibernator-api --duration 1h)"
kubectl -n hibernator-system port-forward svc/hibernator-apiserver 8090:8090 &
curl -H "Authorization: Bearer ${TOKEN}" http://localhost:8090/api/v1/me
```

The caller is the ServiceAccount itself, with the subject `sa:<namespace>/<name>` (here `sa:ci/deployer`) and the group `sa-ns:<namespace>` (`sa-ns:ci`). Bind those in the [access policy](#access-control) like any other subject:

```csv
g, sa:ci/deployer, role:admin
g, sa-ns:build, role:readonly
```

The baseline role (`apiServer.rbacPolicy.defaultRole`, `role:readonly` by default) applies to every authenticated caller, ServiceAccounts included. Set it to an empty string if ServiceAccounts should only get what you bind explicitly.

### Signing out and revocation

- **Fixed mode:** Signing out clears `hibernator_token` in the browser. Because there is no server-side store, a copied cookie stays valid until it expires (up to `ui.session.ttlSeconds`).
- **Refresh mode:** Signing out reads `sid` from `hibernator_token` (even if the 5-minute access cookie already expired, as long as its signature is valid), deletes `hibernator:ui:sess:<sid>` in Valkey/Redis, and clears all three cookies. The refresh token stops working immediately, and any copied access cookie expires within its remaining access TTL (at most 5 minutes by default). Already-open SSE streams stay open until closed.
- **Revoking a session by hand:** Delete the key directly in Valkey/Redis (`valkey-cli DEL hibernator:ui:sess:<sid>`). The 22-character `<sid>` is the `sid` claim in `hibernator_token` and the prefix before the dot in `hibernator_refresh`.

### Recommended production setup

The defaults are chosen so a quick install works without extra infrastructure (fixed mode) and adding a best-effort Valkey/Redis cache never locks operators out during a cache blip (`enforceServerSession: false`). For production, use the following setup:

| Area | Default | Recommended setup | Why |
|------|---------|-------------------|-----|
| **Session store** | Unset (fixed 15-min cookie) | Enable refresh mode via `ui.session.valkey.existingSecret` with TLS (`valkeys://` or `rediss://`) | Shrinks stolen access-cookie exposure from 15 min to 5 min, enables server-side logout/revocation, adds single-use rotation with replay revocation, and keeps credentials out of Helm values and Pod specs. |
| **Store isolation** | Shared store, no app-enforced ACL | Dedicated Valkey/Redis ACL user limited to `~hibernator:ui:*` + `default off` + NetworkPolicy | The session store is a trust anchor: anyone who can write `hibernator:ui:sess:*` can forge a user identity and groups. |
| **Outage posture** | `ui.session.enforceServerSession: false` | Keep `false` for best-effort/ephemeral caches; set `true` where strict revocation compliance is mandatory | `false` preserves console access during transient cache outages by falling back to a 15-min fixed cookie; `true` fails closed with `503` so no unrevocable fallback cookie is ever issued. |
| **Session lifetimes** | `300s` access / `86400s` (1d) idle / `604800s` (7d) cap | Defaults for internal/VPN consoles; tighten idle to `1800`–`14400` and cap to `28800`–`86400` if team membership changes frequently or devices are higher risk | Access TTL bounds stolen-cookie and post-revoke latency; idle timeout bounds how long an unattended stolen refresh token could sit before a refresh conflict revokes it; max cap bounds group staleness. |
| **Signing key** | Auto-generated Secret | Externally managed Secret via `ui.session.existingSecret` (≥ 32 random bytes, tight RBAC) | Mandatory for `helm template` and Argo CD (which cannot `lookup` cluster Secrets) and protects the key that can mint access cookies. |
| **Public URL & TLS** | Origin from proxy headers if unset; `Secure=true` in prod | Set explicit `ui.publicUrl=https://...` on its own host, keep `Secure=true`, never expose port `8090` | Prevents spoofed `Host`/`X-Forwarded-*` headers in OAuth callbacks and CSRF `Origin` checks, encrypts cookies in transit, and isolates `hibernator-api`. |
| **Trusted UI ServiceAccount & API ingress** | Dedicated SA created; no NetworkPolicy shipped | Restrict K8s RBAC for `serviceaccounts/token` and `pods/portforward` in the release namespace; add a NetworkPolicy limiting `hibernator-api:8090` ingress to UI pods | Anyone who can mint an `hibernator-api`-audience token for the trusted UI ServiceAccount can send arbitrary `X-Hibernator-*` headers and impersonate any user or group. |
| **Baseline RBAC** | `apiServer.rbacPolicy.defaultRole: role:readonly` | Set `defaultRole: ""` with explicit team/org bindings and an org-restricted OAuth app | Prevents every authenticated user from reading all namespaces, plans, and logs by default. |

```yaml
apiServer:
  enabled: true
  rbacPolicy:
    defaultRole: ""

valkey:
  addr: valkeys://hibernator:<controller-password>@valkey.hibernator-system.svc:6380

ui:
  enabled: true
  publicUrl: https://hibernator.example.com
  oauth:
    existingSecret: hibernator-oauth
  session:
    existingSecret: hibernator-ui-session
    # enforceServerSession: true   # uncomment to fail closed (503) instead of fixed-cookie fallback
    valkey:
      existingSecret: hibernator-ui-valkey  # holds valkeys://hibernator-ui:<ui-password>@...
```

## Delegating Sign-in to an Auth Proxy

If your cluster already has single sign-on at the edge, `hibernator-ui` can leave sign-in to it. This is the **auth proxy mode**. A gateway filter (for example oauth2-proxy with Redis, in front of Dex) owns the user's session. It forwards each request to `hibernator-ui` with a Dex-issued JWT in `Authorization: Bearer`. `hibernator-ui` checks that token itself and keeps no session, cookie or provider credential of its own.

```text
Browser → gateway (oauth2-proxy + Dex, owns the SSO session) → hibernator-ui → hibernator-api
```

The mode is off unless you set `AUTH_PROXY_ENABLED=true`. Without it every other `AUTH_PROXY_*` variable is ignored and the UI uses GitHub or GitLab sign-in as before. With it, the auth proxy mode takes priority over GitHub and GitLab: their variables are ignored and `hibernator-ui` logs a warning listing which ones it ignored.

### What `hibernator-ui` checks

Every request must carry a bearer token that passes all of these checks. Nothing is read from `X-Auth-Request-*` or from `X-Hibernator-*` headers sent by the client; they are dropped.

- The signature, against the keys at `AUTH_PROXY_JWKS_URL`. Only RSA, ECDSA and EdDSA algorithms are accepted. The keys are fetched by `hibernator-ui` (the server), never by the browser. An unknown `kid` triggers a refresh of the key set, at most once every 10 seconds, so a Dex key rotation needs no restart.
- The issuer equals `AUTH_PROXY_JWT_ISSUER` exactly, and the audience contains `AUTH_PROXY_JWT_AUDIENCE`.
- The token has an `exp` that has not passed, and its `nbf`, if present, has.
- The identity claims are usable: `preferred_username` (the user), `email` and `groups` (a JSON array of strings). A token without a user name is refused.

Groups that are empty, contain a comma, are not ASCII, are longer than 256 characters or fall beyond the first 200 are dropped and the request still succeeds. `hibernator-api` reads `X-Hibernator-Groups` as a comma-separated list, which is why a group name with a comma cannot be passed on. A `groups` claim that is not an array is refused.

### Settings

| Variable | Required | Meaning |
|----------|----------|---------|
| `AUTH_PROXY_ENABLED` | yes | `true` turns the mode on. Any value other than `true` or `false` also turns it on and then fails the configuration check, so a typo never falls back to another mode. |
| `AUTH_PROXY_JWKS_URL` | yes | The Dex key set, for example `https://dex.example.com/keys`. |
| `AUTH_PROXY_JWT_ISSUER` | yes | The exact `iss` value the tokens carry. |
| `AUTH_PROXY_JWT_AUDIENCE` | yes | A value the token's `aud` must contain, normally the OAuth client ID of the gateway. |
| `AUTH_PROXY_LOGOUT_URL` | yes | Where **Sign out** sends the browser, for example the oauth2-proxy `sign_out` URL. |

An invalid or incomplete configuration stops `hibernator-ui` at startup, and the pod does not become Ready.

### Enabling it with Helm

Enable `ui.authProxy` in your Helm values:

```yaml
ui:
  authProxy:
    enabled: true
    jwksUrl: https://dex.example.com/keys
    jwtIssuer: https://dex.example.com
    jwtAudience: hibernator-gateway
    logoutUrl: https://hibernator.example.com/oauth2/sign_out
```

When `ui.authProxy.enabled` is `true`, the chart sets `AUTH_PROXY_ENABLED=true` and the four `AUTH_PROXY_*` variables, skips creating the session Secret (`<ui fullname>-session`), and omits `BFF_SESSION_*` and OAuth environment variables. Leave `ui.publicUrl` unset unless the gateway needs it for something else. If you prefer to inject any of the four `AUTH_PROXY_*` variables from an external ConfigMap or Secret via `ui.extraEnv`, you can leave the corresponding `ui.authProxy.*` field empty.

### The gateway's part

`hibernator-ui` has no service mesh to rely on, only the network, so the gateway has to do its share:

- Send the Dex JWT in `Authorization: Bearer` on every request to `hibernator-ui`, and answer an unauthenticated browser request with `401` when it carries `Accept: application/json`. The page's own API calls send that header; the gateway should send a browser navigation to sign-in instead.
- Strip `X-Auth-Request-*` and `X-Hibernator-*` from incoming requests. `hibernator-ui` ignores them anyway, but a NetworkPolicy that only lets the gateway reach the UI pod keeps the token check the only way in.
- When serving under a path prefix, follow [Deploying with a path prefix](#deploying-with-a-path-prefix).

### What `hibernator-api` receives

`hibernator-ui` never forwards the Dex token. For each API call it removes the incoming `Authorization`, `Cookie`, `X-Forwarded-*`, `X-Auth-Request-*` and `X-Hibernator-*` headers, then sends its own ServiceAccount token plus `X-Hibernator-User`, `X-Hibernator-Email` and `X-Hibernator-Groups`, taken from the verified claims. `hibernator-api` then trusts those headers exactly as described in [Sessions and API Authentication](#sessions-and-api-authentication).

The user name and the groups reach [Access Control](#access-control) as they are in the token, with no prefix. Bind roles to the `preferred_username` value or to a Dex group name directly:

```csv
g, alice, role:admin
g, platform-admins, role:admin
```

### Sign-in and sign-out in this mode

- `GET /api/auth/me` returns `{ "subject", "email", "groups" }` from the verified token. It is available in every mode. It answers `401` for a missing, invalid or expired token, `403` for a valid token with no usable identity and `503` for a misconfiguration.
- The sign-in, callback, refresh and development sign-in routes answer `404`. `GET /api/auth/providers` returns `{ "providers": [], "mode": "auth-proxy" }`.
- **Sign out** navigates to `GET /api/auth/logout`, which redirects to `AUTH_PROXY_LOGOUT_URL`. A cross-site request is sent to the console root instead, so another site cannot sign users out. `POST /api/auth/logout` answers `{ "redirectUrl": "<AUTH_PROXY_LOGOUT_URL>" }`.
- When the SSO session ends, an API call answers `401` and the page reloads once so the gateway can send the browser through sign-in. Reloads are capped at two per five minutes, so a misbehaving gateway cannot cause a loop.
- If the key set cannot be fetched (timeout, network error, bad response), `hibernator-ui` answers `503` and shows an "Authentication service unavailable" panel instead of treating the token as invalid. Keys it already holds keep working during the outage.

To see this mode work without Dex or oauth2-proxy, run `make demo-ui-auth-proxy` from a checkout of the repository. It starts a throwaway local cluster with demo data and a mock SSO gateway with a sign-in page; add `DEMO_PREFIX=/hibernator` to serve it under a path prefix. The gateway is a demo mock and must not be used outside local development.

## Access Control

Access is decided by a [Casbin](https://casbin.org) policy, written in the same style as Argo CD RBAC and stored in a ConfigMap (`apiServer.rbacPolicy.configMapName`, default `hibernator-rbac-cm`). `hibernator-api` reloads it when the ConfigMap changes, so no restart is needed.

### Rules

```csv
p, <subject>, <resource>, <action>, <object>, <allow|deny>
g, <user-or-group>, <role>
```

| Part | Values |
|------|--------|
| resource | `plans`, `exceptions`, `connectors`, `logs`, `restore`, `timeline`, `statusboard`, `audit`, or `*` |
| action | `get`, `create`, `update`, `delete`, or `*`. On `plans` also the plan actions: `suspend`, `resume`, `override` (also ends an override), `restart`, `retry`, `revert` |
| object | `<namespace>/<name>`, with `*` wildcards (for example `dev-*/*`) |

A `deny` rule always wins over an `allow` rule.

### Subjects

Bind roles to the identities `hibernator-ui` puts in the token:

| Subject | Source |
|---------|--------|
| `team:<org>/<team-slug>` | GitHub team membership |
| `org:<org>` | GitHub organization membership |
| `group:<full/group/path>` | GitLab group membership |
| `github:<login>` / `gitlab:<username>` | A single user |

In [auth proxy mode](#delegating-sign-in-to-an-auth-proxy) the subjects are the raw token values instead: the `preferred_username` claim for a user and each entry of the `groups` claim for a group.

### Default policy

The chart ships three roles and sets `role:readonly` as the default role. The default role is a baseline: every signed-in user gets it, in addition to the roles bound to them with `g` lines. `audit` is intentionally excluded from `role:readonly` and granted via `role:auditor` or `role:admin`.

```csv
p, role:readonly, plans,       get, */*, allow
p, role:readonly, exceptions,  get, */*, allow
p, role:readonly, connectors,  get, */*, allow
p, role:readonly, logs,        get, */*, allow
p, role:readonly, restore,     get, */*, allow
p, role:readonly, timeline,    get, */*, allow
p, role:readonly, statusboard, get, */*, allow

p, role:admin, *, *, */*, allow

p, role:auditor, audit, get, */*, allow
```

!!! warning
    Anyone who can sign in with your OAuth application can read every plan, exception and runner log, and a role bound to a user can only add to that. To limit people to their own namespaces, set `apiServer.rbacPolicy.defaultRole` to an empty string, as in the example below. Also restrict the OAuth application to your organization.

### Example: a team limited to its namespaces

```yaml
apiServer:
  rbacPolicy:
    defaultRole: ""   # grant nothing by default; access comes only from the g lines
    policyCSV: |
      p, role:admin, *, *, */*, allow

      p, role:dev-team, plans, *, dev-*/*, allow
      p, role:dev-team, exceptions, *, dev-*/*, allow
      p, role:dev-team, connectors, get, dev-*/*, allow
      p, role:dev-team, logs, get, dev-*/*, allow
      p, role:dev-team, restore, get, dev-*/*, allow
      p, role:dev-team, timeline, get, dev-*/*, allow
      p, role:dev-team, statusboard, get, dev-*/*, allow

      g, team:my-org/dev-team, role:dev-team
      g, team:my-org/platform-admins, role:admin
      g, github:octocat, role:admin
```

`plans, *` includes the plan actions. To let people run actions without editing plans, grant the actions one by one, for example an on-call role:

```csv
p, role:oncall, plans, get, */*, allow
p, role:oncall, plans, suspend, */*, allow
p, role:oncall, plans, resume, */*, allow
p, role:oncall, plans, retry, */*, allow
```

Changing restore data in the [Restore Data explorer](#restore-data-explorer) needs `restore update`, which the default policy grants only to `role:admin`. To give it to a team, add a line such as `p, role:dev-team, restore, update, dev-*/*, allow`.

Lists and the status board only show what the user may `get`, so a team sees its own plans and nothing else. Live updates and activity notifications follow the same rule: plan events need `statusboard`, exception events need `exceptions` and connector events need `connectors`.

### What the UI needs

| Screen | Required permission |
|--------|---------------------|
| Status board | `statusboard get` |
| Activity notifications | `statusboard get` (plus `exceptions get` and `connectors get` for those categories) |
| Plan list and detail | `plans get` |
| Create, edit, delete plan | `plans create`, `update`, `delete` |
| Plan actions menu | `plans suspend`, `resume`, `override`, `restart`, `retry`, `revert` (each item needs its own) |
| Exception list and detail | `exceptions get` |
| Create, edit, delete exception | `exceptions create`, `update`, `delete` |
| Connector list and detail | `connectors get` |
| Create, edit, delete connector | `connectors create`, `update`, `delete` |
| Timeline and Upcoming | `timeline get` |
| Live runner logs | `logs get` |
| Restore data on the plan page | `restore get` |
| Restore Data explorer: view and export | `restore get` |
| Restore Data explorer: change and import | `restore update` |
| Audit Trail (view and export) | `audit get` (`*/*`, excluded from `role:readonly`) |

### Cross-namespace references

Runners read the connectors and Secrets a plan names with the controller's identity, so `hibernator-api` checks every reference on each create and update, whether or not it changed:

- A connector's credentials Secret (`secretRef`, `kubeconfigRef`) must be in the connector's own namespace. An empty namespace means that one. Secrets are not part of the policy, so no rule can grant this, and the API answers `400 validation_failed`.
- A plan target's `connectorRef`, or a `K8SCluster`'s `providerRef`, may name a connector in another namespace only if you have `connectors get` on that connector (`<namespace>/<name>`). Otherwise the API answers `403 reference_forbidden`. References in the object's own namespace need no extra permission.

These checks cover writes through the UI and the API. Objects applied with `kubectl` or GitOps are not checked.

## Valkey

Valkey (or Redis) is optional and can either be deployed inside the cluster by this chart (`valkey.deployment.enabled: true`, disabled by default) or pointed at an external instance separately for the controller/API (`valkey.existingSecret` / `valkey.addr`) and for Web UI server-side sessions (`ui.session.valkey`):

| Component | Setting | Used for | Without it |
|-----------|---------|----------|------------|
| Bundled in-cluster Valkey | `valkey.deployment.enabled: true` | Ephemeral in-cluster `valkey/valkey:8-alpine` Deployment with automatic ACL isolation (`hibernator` + `hibernator-ui`, `default` off) wired to both controller and UI (when `ui.session.valkey` is unset) | No Valkey pod is deployed by this chart. |
| Controller & `hibernator-api` | `valkey.existingSecret` (or `valkey.addr`) | Live SSE fan-out, view caching (status board, timeline), live runner logs, shared activity feed (7-day retention, cross-replica deduplication, actor attribution), and shared 30-day audit trail (`hibernator:audit:entries`, up to 10,000 entries) across replicas | Each replica only sees its own events, keeps local in-memory ring buffers (200 activity events, 1,000 audit entries), and computes views per request. |
| `hibernator-ui` | `ui.session.valkey.existingSecret` (or `.addr`) | Server-side revocable refresh sessions (`hibernator:ui:sess:*`) with single-use token rotation | UI stays in fixed mode (single 15-min cookie, no refresh, no server-side revoke). |

### Bundled Valkey (`valkey.deployment.enabled`)

For a self-contained HA install without operating an external Valkey/Redis service, enable the optional bundled Deployment:

```yaml
valkey:
  deployment:
    enabled: true
    # Optional for Argo CD / GitOps (prevents generated passwords rotating on `helm template`).
    # Use alphanumeric passwords without trailing newlines so URL interpolation needs no encoding:
    # auth:
    #   existingSecret: hibernator-valkey-auth # keys: controller-password, ui-password
```

With `valkey.deployment.enabled: true` (and `valkey.deployment.auth.enabled: true`, the default), the chart creates an ephemeral Valkey Deployment (`--save "" --appendonly no --maxmemory 128mb --maxmemory-policy volatile-lru`), ClusterIP Service, and auth Secret, automatically wiring the controller (`VALKEY_ADDR` as user `hibernator`) and—when `ui.enabled: true` and `ui.session.valkey` is unset—the Web UI (`BFF_VALKEY_ADDR` as user `hibernator-ui`). `valkey.deployment.enabled` is mutually exclusive with `valkey.addr` and `valkey.existingSecret`.

#### Bundled Valkey with Persistence (Opting Out of Built-In Flags)

If you want UI sessions, the 7-day activity feed, and the 30-day audit trail to survive Valkey pod restarts, opt out of the built-in ephemeral flags using `valkey.deployment.args`, replace the built-in `data` `emptyDir` volume with a `PersistentVolumeClaim` via `valkey.deployment.volumes`, and set `strategy.type: Recreate` (for `ReadWriteOnce` PVCs):

```yaml
valkey:
  deployment:
    enabled: true
    strategy:
      type: Recreate
    # Optional for Argo CD / GitOps:
    # auth:
    #   existingSecret: hibernator-valkey-auth # keys: controller-password, ui-password
    args:
      - --port
      - "6379"
      - --save
      - "300"
      - "1"
      - --appendonly
      - "yes"
      - --appendfsync
      - everysec
      - --maxmemory
      - 128mb
      - --maxmemory-policy
      - volatile-lru
      - --dir
      - /data
    # Optional extra environment variables (can be referenced as $(VAR) in custom args):
    extraEnv: []
    # Providing a volume named `data` replaces the built-in emptyDir mounted at /data:
    volumes:
      - name: data
        persistentVolumeClaim:
          claimName: hibernator-valkey-data
```

When `valkey.deployment.auth.enabled: true` (recommended), `--aclfile /tmp/users.acl` is still appended automatically after your custom `args` (so a mounted `.conf` file can be passed first), and the controller (`hibernator`) and Web UI (`hibernator-ui`) keep ACL isolation without manual password wiring. Keep `--port` in custom `args` aligned with `valkey.deployment.port`. If you also want to opt out of ACLs completely (for example to use `--requirepass "$(VALKEY_PASSWORD)"` via `args` and `extraEnv`), set `valkey.deployment.auth.enabled: false`—liveness/readiness probes automatically switch to TCP (`tcpSocket`) when custom `args` are supplied with ACL auth disabled, and you can override `VALKEY_ADDR` via `extraEnv` (and `BFF_VALKEY_ADDR` via `ui.extraEnv`) without duplicate env keys.

### External Valkey

When pointing at an external Valkey that requires authentication or TLS (`valkeys://user:password@host:6379/0`), store the URL in Kubernetes Secrets and reference them with `valkey.existingSecret` and `ui.session.valkey.existingSecret` (default key: `valkey-addr`) so credentials never appear in Helm values or pod args:

```bash
kubectl -n hibernator-system create secret generic hibernator-valkey \
  --from-literal=valkey-addr="valkeys://hibernator:CONTROLLER-PASSWORD@valkey.hibernator-system.svc:6379/0"

kubectl -n hibernator-system create secret generic hibernator-ui-valkey \
  --from-literal=valkey-addr="valkeys://hibernator-ui:UI-PASSWORD@valkey.hibernator-system.svc:6379/0"
```

```yaml
valkey:
  existingSecret: hibernator-valkey
  # secretKey: valkey-addr

ui:
  session:
    valkey:
      existingSecret: hibernator-ui-valkey
      # secretKey: valkey-addr
```

Both can point at the same Valkey/Redis instance, **provided you isolate keys with ACLs**. Because `hibernator-ui` trusts the identity stored under `hibernator:ui:sess:*`, give the UI its own ACL user limited to `~hibernator:ui:*` and exclude that pattern from the controller/API user:

```text
# UI: session keys only, no pub/sub channels, no other commands.
ACL SETUSER hibernator-ui on >UI-PASSWORD ~hibernator:ui:* -@all +eval +hmget +hget +hset +del +pexpire +time +info
# Controller and hibernator-api: their own keys and channels, never hibernator:ui:*.
ACL SETUSER hibernator on >CONTROLLER-PASSWORD ~hibernator:view* ~hibernator:exec:* ~hibernator:activity:* ~hibernator:audit:* &hibernator:* +@all -@dangerous
ACL SETUSER default off
```

Pair the ACL with a NetworkPolicy and TLS (`valkeys://` or `rediss://`). Never expose Valkey outside the cluster.

If `valkey.addr` is unreachable at controller startup, the API falls back to in-memory state and logs a warning. If `ui.session.valkey` is unreachable, the UI falls back to fixed-mode sign-in by default (`ui.session.enforceServerSession: false`), or answers `503` when `ui.session.enforceServerSession: true`.

!!! note
    Live runner logs show what a running execution is writing now. Finished executions do not keep a log stream in the UI. Read their logs from the runner pod or your cluster logging.

## Running Behind a Proxy

Set `ui.publicUrl` to the address users type in the browser. It is used to build the OAuth callback URL. Without it, `hibernator-ui` derives the address from `X-Forwarded-Proto`, `X-Forwarded-Host` and `Host`, which is only as trustworthy as the proxy in front of it.

The session cookie is marked `Secure` when the UI runs in production mode, which the chart image does. `BFF_COOKIE_SECURE=true` or `false`, set through `ui.extraEnv`, overrides that.

## Deploying with a path prefix

!!! warning "Two gateway routes are required"
    To serve the console under a path prefix (for example `https://example.com/team-a/hibernator/`), route `/<prefix>/*` to `hibernator-ui` with the prefix stripped and `X-Forwarded-Prefix: /<prefix>` set (overwrite any client value), **and** route `/_hibernator/*` to the same pod without stripping. The image is built once; its JavaScript, CSS and fonts always load from the fixed `/_hibernator/_next/...` namespace, so one image works under any prefix. Without the asset route the page loads with no JavaScript or styling.

The asset files are content-hashed and served as immutable, so they can be cached, and they contain no secrets, so that route may bypass your auth filter (your policy choice). With no gateway at all, nothing is needed. The build argument `BFF_ASSET_PREFIX` changes the namespace or disables it (`none`) for plain standalone use. Route tables and Gateway API and Traefik examples are in the [UI README](https://github.com/ardikabs/hibernator/blob/main/ui/README.md#serving-under-a-sub-path).

## Troubleshooting

| Symptom | Likely cause |
|---------|--------------|
| Provider shows a redirect URI mismatch | `ui.publicUrl` differs from the callback URL registered with the provider, including scheme and port. |
| Every API call answers `401` after sign-in | The UI's projected token is missing, expired or for another audience, so the TokenReview fails. Check `apiServer.auth.audience` and the `api-token` volume of the UI pod. |
| Every user appears as `sa:<namespace>/<name>` | The UI's ServiceAccount is not the trusted one, so its headers are ignored. Compare `apiServer.auth.trustedServiceAccount` with `ui.serviceAccount`. |
| The UI answers `503` with `bff_unavailable` | The UI cannot read its projected token (`BFF_API_TOKEN_FILE`) or has no `BFF_SESSION_SECRET`. Look at the UI pod log. |
| UI pod stays NotReady (`GET /api/auth/providers` answers `503 misconfigured`) | Invalid `BFF_SESSION_SECRET`, unparseable `BFF_VALKEY_ADDR`, invalid `BFF_ENFORCE_SERVER_SESSION`, or out-of-range TTL/idle/cap values (`ttl <= idle <= cap`, `ttl <= 86400`, `cap <= 2592000`). The response and pod log name the offending variable. |
| Sign-in, refresh, or logout answers `503 session_store_unavailable` | `ui.session.valkey` is unreachable. With `ui.session.enforceServerSession: true`, sign-in and refresh fail closed until Valkey/Redis recovers; with `false` (default), sign-in falls back to a fixed cookie while background refreshes return `503` until the store returns. |
| User is signed out unexpectedly in refresh mode | Either the session hit `idleTimeoutSeconds` / `maxAgeSeconds`, Valkey restarted without persistence, or a rotated refresh token was replayed outside the 15-second grace window (check UI pod logs for `refresh token reuse detected sid=...`). |
| Everyone is signed out after each deploy | The session key is regenerated on every render (`helm template`, Argo CD). Set `ui.session.existingSecret`. |
| `403` on a page that used to work | The user's team or group no longer maps to a role. Check the `g` lines and sign in again. |
| An edit answers `409 gitops_managed` | The plan is managed by Argo CD or Flux. Change it in Git, or add a `ScheduleException`. |
| Deleting a connector answers `409 connector_in_use` | A plan target or a `K8SCluster` still references it. The error and the detail page list them; change those first. |
| A connector stays **Not probed** | No active plan uses it, so the controller skips it. Use it in a plan, or set `operator.connector.probeUnreferenced`. |
| Pages do not update live, or the top bar stays on **Reconnecting…** | Check that `valkey.addr` is set when running several replicas, and that the Ingress does not buffer `text/event-stream` responses. |
| Auth proxy mode: every request answers `401` | The token fails a check. Compare `AUTH_PROXY_JWT_ISSUER` (exact match) and `AUTH_PROXY_JWT_AUDIENCE` with the token's `iss` and `aud`, and check that the gateway sends `Authorization: Bearer` with the Dex token. |
| Auth proxy mode: `403` after sign-in | The token has no `preferred_username`, or `groups` is not a JSON array of strings. Add the claims in Dex. |
| Auth proxy mode: `503` with "Authentication service unavailable" | `hibernator-ui` cannot fetch `AUTH_PROXY_JWKS_URL`. Check that the pod can reach Dex and that the URL returns a key set. |
| Auth proxy mode: pod never becomes Ready | An `AUTH_PROXY_*` value is missing or invalid. The pod log names it. |
| Auth proxy mode: the page keeps showing the sign-in prompt | The gateway does not answer an expired session with `401` for `Accept: application/json`, or the reload limit (two per five minutes) was reached. Reload the page after signing in again. |
| API answers `503` | `hibernator-api` could not complete a TokenReview, so check that the controller can reach the Kubernetes API and may `create` `tokenreviews`. |

## See Also

- [REST API Reference](../reference/rest-api.md)
- [Installation](../getting-started/installation.md)
- [Schedule Exceptions](schedule-exceptions.md)
