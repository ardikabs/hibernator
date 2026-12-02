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
| **Status board** (home) | Every plan with its phase, next event and active exceptions. Filter by namespace, phase, team, environment, connector or executor, and group by namespace, team, environment or phase. |
| **Plan detail** | Targets, execution history, a dependency graph, wakeup readiness, referenced exceptions and the plan YAML. A running execution streams its logs live. |
| **Create and edit plans** | Forms for `HibernatePlan` and `ScheduleException`. |
| **Exceptions** | All `ScheduleException` resources, filtered by plan, state and type. |
| **Upcoming** | A chronological feed of the next hibernate and wakeup events across plans. |
| **Timeline** | A Gantt-style projection of each plan's schedule over a chosen range, with exceptions applied. |

Times show the plan's own time zone and your browser's side by side. A switch in the header shows only one of them.

The pages update on their own. A change to any plan, exception or connector, whoever made it (UI, `kubectl` or GitOps), reaches open pages within a moment. If the connection drops, the pages reload when it comes back.

### Wakeup Readiness

The plan detail page reports whether a wakeup is likely to work, based on the restore data captured at shutdown and the health of the connectors the targets use.

| Status | Meaning |
|--------|---------|
| `Ready` | Restore data is present, current and non-empty, with nothing excluded. |
| `Degraded` | Restore data is partial, stale or empty, or some resources were excluded. |
| `Unknown` | Restore data is missing or unreadable. |

### Plans Managed by GitOps

The UI only edits or deletes a plan or exception that it can safely own:

| Ownership | Marker | Edit and delete |
|-----------|--------|-----------------|
| `hibernator` | Label `app.kubernetes.io/managed-by: hibernator`, set on everything created through the UI | Allowed |
| `naked` | No GitOps marker, for example created with `kubectl` or `kubectl-hibernator` | Allowed |
| `gitops` | Argo CD (`argocd.argoproj.io/instance` label or `argocd.argoproj.io/tracking-id` annotation) or Flux (`kustomize.toolkit.fluxcd.io/name`, `helm.toolkit.fluxcd.io/name`) | Read-only, the API answers `409 gitops_managed` |

A GitOps controller would revert a UI edit, so the UI refuses it. Creating a separate `ScheduleException` for a GitOps-managed plan is still allowed. See [Schedule Exceptions](schedule-exceptions.md).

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
| resource | `plans`, `exceptions`, `connectors`, `logs`, `timeline`, `statusboard`, or `*` |
| action | `get`, `create`, `update`, `delete`, or `*` |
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
      p, role:dev-team, timeline, get, dev-*/*, allow
      p, role:dev-team, statusboard, get, dev-*/*, allow

      g, team:my-org/dev-team, role:dev-team
      g, team:my-org/platform-admins, role:admin
      g, github:octocat, role:admin
```

Lists and the status board only show what the user may `get`, so a team sees its own plans and nothing else. Live updates follow the same rule: plan events need `statusboard`, exception events need `exceptions` and connector events need `connectors`.

### What the UI needs

| Screen | Required permission |
|--------|---------------------|
| Status board | `statusboard get` |
| Plan list and detail | `plans get` |
| Create, edit, delete plan | `plans create`, `update`, `delete` |
| Exception list and detail | `exceptions get` |
| Create, edit, delete exception | `exceptions create`, `update`, `delete` |
| Connector readiness | `connectors get` |
| Timeline and Upcoming | `timeline get` |
| Live runner logs | `logs get` |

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
| Pages do not update live | Check that `valkey.addr` is set when running several replicas, and that the Ingress does not buffer `text/event-stream` responses. |
| API answers `503` | `hibernator-api` could not complete a TokenReview, so check that the controller can reach the Kubernetes API and may `create` `tokenreviews`. |

## See Also

- [REST API Reference](../reference/rest-api.md)
- [Installation](../getting-started/installation.md)
- [Schedule Exceptions](schedule-exceptions.md)
