# Web UI

The Web UI shows the whole fleet of `HibernatePlan` and `ScheduleException` resources in a browser, and lets people create, edit and watch them without `kubectl`. It is optional and off by default.

Two components make it up:

| Component | What it does | Where it runs |
|-----------|--------------|---------------|
| `hibernator-api` | Versioned REST and SSE API. It authenticates every caller, enforces access control and reads or writes the Hibernator resources. | Inside the controller pods, enabled with `--enable-api-server`. |
| `hibernator-ui` | Next.js app that serves the pages, handles the GitHub or GitLab sign-in and relays API calls and live updates to the browser. | Its own Deployment. |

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

Times show the plan's own time zone and your browser's side by side. A switch in the header shows only one of them.

The pages update on their own. A change to any plan, exception or connector, whoever made it (UI, `kubectl` or GitOps), reaches open pages within a moment. If the connection drops, the pages reload when it comes back. The badge in the top bar reads **Live**, with a lit lantern, while the console is connected. Hover over it, or tab to it, to see when the console last synced with the controller, a countdown to the next check-in (every 15 seconds by default), and the connection state. It reads **Reconnecting…** or **Offline** when the connection is lost, and the details then show the time of the last sync.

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
| **Suspend** | Not suspended through `spec.suspend` | Holds the plan until a deadline: 1, 4 or 8 hours, until the next scheduled wakeup, or a time you pick. An optional reason is recorded. On an already suspended plan it reads **Extend suspension**. | `suspend --until` |
| **Resume now** | Suspended by the UI or the `suspend-until` annotation | Ends the suspension early. | `resume` |
| **Override schedule** | Active or Hibernated, no override | Forces the plan to hibernate or wake up, until a time you pick or until someone ends it. Optionally starts a fresh cycle. | `override --to` |
| **End override** | An override is active | Hands control back to the schedule. | `override --disable` |
| **Restart last operation** | Active or Hibernated, after at least one cycle | Re-runs the last hibernation or wakeup on every target. Optionally starts a fresh cycle. | `restart` |
| **Retry** | Error | Retries the failed operation now. | `retry` |
| **Revert** | Error | Wakes the targets that did hibernate and skips the ones that failed. | `revert` |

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

**The user's session.** After sign-in, `hibernator-ui` reads the user's identity and group memberships from the provider, discards the provider token, and keeps the identity in the `hibernator_token` cookie, signed with a key that only the UI knows. The cookie is `HttpOnly`. It is never sent to `hibernator-api`, and there is no session store.

**The UI calling the API.** Every request `hibernator-ui` makes to `hibernator-api` carries the UI's own Kubernetes ServiceAccount token as a bearer token, together with three headers that name the signed-in user: `X-Hibernator-User`, `X-Hibernator-Email` and `X-Hibernator-Groups`. The token is projected into the UI pod for the audience `hibernator-api` and rotated by the kubelet. `hibernator-api` validates it with a Kubernetes [TokenReview](https://kubernetes.io/docs/reference/access-authn-authz/authentication/#service-account-tokens), so Kubernetes does the cryptography and no key is shared between the two components.

`hibernator-api` reads those headers only when the token belongs to the *trusted UI ServiceAccount*. Headers sent by anyone else are ignored and never reach the request handlers, and a request from the trusted ServiceAccount that names no user is refused with `401`. It keeps the result of a TokenReview for up to 30 seconds, never longer than the token itself lives, and remembers a rejected token for 5 seconds.

| Setting | Default | Notes |
|---------|---------|-------|
| `ui.session.ttlSeconds` | `900` | Lifetime of the session cookie. A user whose cookie expires is asked to sign in again. |
| `ui.session.existingSecret` | empty | The cookie signing key. See [The session key](#the-session-key). |
| `ui.apiToken.expirationSeconds` | `3600` | Lifetime of the projected token, at least `600`. |
| `ui.serviceAccount.*` | created | The ServiceAccount the UI pod runs as. |
| `apiServer.auth.audience` | `hibernator-api` | The audience the token must be issued for. |
| `apiServer.auth.trustedServiceAccount.name` / `.namespace` | the UI's ServiceAccount, release namespace | Set these to trust an externally deployed UI instead. |

Because the cookie is short-lived, a change to a user's team membership takes effect at their next sign-in at the latest.

!!! warning
    The trusted ServiceAccount can name any user, so anyone who can create tokens for it (the `serviceaccounts/token` permission) can act as anyone. Keep that permission tight, and give the UI no other use of that ServiceAccount.

The controller needs `create` on `tokenreviews`. The chart grants it when `rbac.create` is `true`.

### The session key

The chart creates a Secret named `<fullname>-ui-session` (`hibernator-ui-session` for a release named `hibernator`) holding a random key the first time you install, and keeps the same key on upgrades by reading it back from the cluster. `helm template` and Argo CD render without cluster access, so they would generate a new key on every render and sign everyone out. In those setups, create the Secret yourself:

```bash
kubectl -n hibernator-system create secret generic hibernator-ui-session \
  --from-literal=session-secret="$(openssl rand -hex 32)"
```

and set `ui.session.existingSecret=hibernator-ui-session`. The key must be at least 32 characters, and all UI replicas must share it. Changing it signs every user out.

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

### Signing out

Signing out clears the cookie. `hibernator-api` never sees the cookie, so it cannot revoke it: a copied cookie stays valid until it expires, after at most `ui.session.ttlSeconds`. Lower that value if immediate sign-out matters more than fewer sign-ins. Valkey plays no part in this.

## Access Control

Access is decided by a [Casbin](https://casbin.org) policy, written in the same style as Argo CD RBAC and stored in a ConfigMap (`apiServer.rbacPolicy.configMapName`, default `hibernator-rbac-cm`). `hibernator-api` reloads it when the ConfigMap changes, so no restart is needed.

### Rules

```csv
p, <subject>, <resource>, <action>, <object>, <allow|deny>
g, <user-or-group>, <role>
```

| Part | Values |
|------|--------|
| resource | `plans`, `exceptions`, `connectors`, `logs`, `restore`, `timeline`, `statusboard`, or `*` |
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

### Default policy

The chart ships two roles and sets `role:readonly` as the default role. The default role is a baseline: every signed-in user gets it, in addition to the roles bound to them with `g` lines.

```csv
p, role:readonly, plans,       get, */*, allow
p, role:readonly, exceptions,  get, */*, allow
p, role:readonly, connectors,  get, */*, allow
p, role:readonly, logs,        get, */*, allow
p, role:readonly, restore,     get, */*, allow
p, role:readonly, timeline,    get, */*, allow
p, role:readonly, statusboard, get, */*, allow

p, role:admin, *, *, */*, allow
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

Lists and the status board only show what the user may `get`, so a team sees its own plans and nothing else. Live updates follow the same rule: plan events need `statusboard`, exception events need `exceptions` and connector events need `connectors`.

### What the UI needs

| Screen | Required permission |
|--------|---------------------|
| Status board | `statusboard get` |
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

### Cross-namespace references

Runners read the connectors and Secrets a plan names with the controller's identity, so `hibernator-api` checks every reference on each create and update, whether or not it changed:

- A connector's credentials Secret (`secretRef`, `kubeconfigRef`) must be in the connector's own namespace. An empty namespace means that one. Secrets are not part of the policy, so no rule can grant this, and the API answers `400 validation_failed`.
- A plan target's `connectorRef`, or a `K8SCluster`'s `providerRef`, may name a connector in another namespace only if you have `connectors get` on that connector (`<namespace>/<name>`). Otherwise the API answers `403 reference_forbidden`. References in the object's own namespace need no extra permission.

These checks cover writes through the UI and the API. Objects applied with `kubectl` or GitOps are not checked.

## Valkey

Valkey is optional for a single controller replica and recommended otherwise. It carries state that has to be shared between replicas:

| Used for | Without Valkey |
|----------|----------------|
| Live updates to browsers | Each replica only sees changes it observed itself. |
| Caching the status board and timeline | Views are computed on each request. |
| Live runner logs | Logs reach only the replica that receives them. |

Set it with `valkey.addr` (`host:port` or a URL). If Valkey is unreachable at startup, the API falls back to in-memory state and says so in the controller log.

!!! note
    Live runner logs show what a running execution is writing now. Finished executions do not keep a log stream in the UI. Read their logs from the runner pod or your cluster logging.

## Running Behind a Proxy

Set `ui.publicUrl` to the address users type in the browser. It is used to build the OAuth callback URL. Without it, `hibernator-ui` derives the address from `X-Forwarded-Proto`, `X-Forwarded-Host` and `Host`, which is only as trustworthy as the proxy in front of it.

The session cookie is marked `Secure` when the UI runs in production mode, which the chart image does. `BFF_COOKIE_SECURE=true` or `false`, set through `ui.extraEnv`, overrides that.

## Troubleshooting

| Symptom | Likely cause |
|---------|--------------|
| Provider shows a redirect URI mismatch | `ui.publicUrl` differs from the callback URL registered with the provider, including scheme and port. |
| Every API call answers `401` after sign-in | The UI's projected token is missing, expired or for another audience, so the TokenReview fails. Check `apiServer.auth.audience` and the `api-token` volume of the UI pod. |
| Every user appears as `sa:<namespace>/<name>` | The UI's ServiceAccount is not the trusted one, so its headers are ignored. Compare `apiServer.auth.trustedServiceAccount` with `ui.serviceAccount`. |
| The UI answers `503` with `bff_unavailable` | The UI cannot read its projected token (`BFF_API_TOKEN_FILE`) or has no `BFF_SESSION_SECRET`. Look at the UI pod log. |
| Everyone is signed out after each deploy | The session key is regenerated on every render (`helm template`, Argo CD). Set `ui.session.existingSecret`. |
| `403` on a page that used to work | The user's team or group no longer maps to a role. Check the `g` lines and sign in again. |
| An edit answers `409 gitops_managed` | The plan is managed by Argo CD or Flux. Change it in Git, or add a `ScheduleException`. |
| Deleting a connector answers `409 connector_in_use` | A plan target or a `K8SCluster` still references it. The error and the detail page list them; change those first. |
| A connector stays **Not probed** | No active plan uses it, so the controller skips it. Use it in a plan, or set `operator.connector.probeUnreferenced`. |
| Pages do not update live, or the top bar stays on **Reconnecting…** | Check that `valkey.addr` is set when running several replicas, and that the Ingress does not buffer `text/event-stream` responses. |
| API answers `503` | `hibernator-api` could not complete a TokenReview, so check that the controller can reach the Kubernetes API and may `create` `tokenreviews`. |

## See Also

- [REST API Reference](../reference/rest-api.md)
- [Installation](../getting-started/installation.md)
- [Schedule Exceptions](schedule-exceptions.md)
