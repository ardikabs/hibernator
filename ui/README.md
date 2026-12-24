# hibernator-ui

The Web UI for Hibernator: a Next.js app that serves the pages and acts as the backend-for-frontend (BFF) in front of `hibernator-api`.

The BFF signs users in with GitHub or GitLab and keeps their identity in a short-lived `hibernator_token` cookie, signed with a key only the BFF knows. It forwards `/api/v1/*` calls and live event streams to the API with its own Kubernetes ServiceAccount token as the bearer token, and names the signed-in user in `X-Hibernator-User`, `X-Hibernator-Email` and `X-Hibernator-Groups` headers, which `hibernator-api` honors only for that ServiceAccount. It makes no permission decisions and does not call the Kubernetes API: `hibernator-api` is the only place access is checked.

For operating the UI (installation, sign-in, access control), see the [Web UI guide](../website/docs/user-guides/web-ui.md).

## Layout

| Path | Contents |
|------|----------|
| `src/app/(dashboard)/` | Pages: status board, connectors, plans, exceptions, upcoming, timeline |
| `src/app/api/auth/` | Sign-in, OAuth callback, logout and provider-list routes |
| `src/app/api/v1/[...path]/` | Proxy to `hibernator-api`, including the SSE streams |
| `src/components/` | Shared components and the fleet-events provider |
| `src/lib/auth/` | Session cookie, OAuth providers, cookies and public-origin handling |
| `src/lib/proxy/` | The proxy to `hibernator-api`, including how the BFF authenticates to it |
| `src/lib/api/` | Generated OpenAPI types and the typed client |
| `src/lib/views/`, `src/lib/forms/`, `src/lib/hooks/` | View models, form helpers and hooks, with unit tests next to them |
| `src/lib/executors/`, `src/lib/params/`, `src/components/params-editor.tsx` | The executor catalog, parameter validation, and the parameters form built from each executor's schema |
| `src/components/combobox.tsx` | The combobox used for executor types, time zones and connector names |
| `src/lib/theme.ts`, `src/components/theme-*.tsx`, `app-footer.tsx` | Light, dark and system appearance: the saved choice, the pre-paint script and the Appearance switch in the footer |
| `public/icon.svg` | Source of the browser and navbar icon. After editing it, run `node scripts/generate-icons.mjs` to rebuild `favicon.ico` and `apple-icon.png` |
| `src/lib/brand.ts` | The product name shown in the tab title, top bar and sign-in card (Hibernator Console) |

## Try It: One-Command Demo

```bash
make demo-ui
```

This starts a throwaway local Kubernetes API server (envtest, no container runtime), seeds demo plans, an exception and an access policy, creates the UI's ServiceAccount with a token for `hibernator-api`, then runs the controller with `hibernator-api` and the UI dev server. The UI and the API therefore trust each other the way they do in a cluster. It needs Go, Node.js 26 and `npm`, and uses ports 3000, 8090, 8080, 8081, 8082 and 9444. Move them with `API_PORT`, `UI_PORT`, `METRICS_PORT`, `PROBE_PORT`, `WEBSOCKET_PORT` and `GRPC_PORT`.

Sign-in normally goes through GitHub or GitLab, so the demo turns on [development sign-in](#development-sign-in). Open <http://localhost:3000> and choose a user:

| User | Access |
|------|--------|
| `github:demo-admin` | Everything |
| `github:alice` | Plans, exceptions and logs in the `team-a` namespace only, and read-only connectors |
| `github:bob` | On-call: read everything, suspend and resume team-a plans |
| `github:carol` | View everything, change nothing |

Press Ctrl-C to stop everything. The cluster runs no Jobs, so a plan that is inside its off-hours window stays `Hibernating` and has no logs. The seed data is in `hack/dev-ui/demo/`.

## Running Against a Real Cluster

You need Node.js 26, and a cluster with the Hibernator CRDs for the API to read. A UI running on your machine has no projected ServiceAccount token, so you mint one yourself; the controller trusts that ServiceAccount to name users.

1. Start Valkey:

    ```bash
    docker compose -f ../hack/dev-ui/compose.yaml up -d valkey
    ```

    The compose file also starts PostgreSQL. Nothing uses it yet, so it can stay off.

2. Create the UI's ServiceAccount and a token for `hibernator-api`:

    ```bash
    kubectl -n hibernator-system create serviceaccount hibernator-ui
    kubectl -n hibernator-system create token hibernator-ui --audience hibernator-api --duration 8h > /path/to/api-token
    ```

3. Run the controller with the API enabled, from the repository root:

    ```bash
    go run ./cmd/controller \
      --enable-api-server \
      --leader-elect=false \
      --enable-webhook=false \
      --valkey-addr=localhost:6379 \
      --api-bind-address=:8090 \
      --api-trusted-sa-namespace=hibernator-system \
      --api-trusted-sa-name=hibernator-ui \
      --rbac-configmap-namespace=hibernator-system \
      --rbac-configmap-name=hibernator-rbac-cm
    ```

4. Configure and start the UI:

    ```bash
    cp .env.example .env.local   # then set BFF_API_TOKEN_FILE, BFF_SESSION_SECRET and the OAuth client IDs
    npm ci
    npm run dev
    ```

    The UI is at <http://localhost:3000>. Register the OAuth application with the callback `http://localhost:3000/api/auth/callback/github` (or `/gitlab`). The token is read again as it nears expiry, so replace the file's contents with a fresh token when it runs out. [`hack/dev-ui/demo.sh`](../hack/dev-ui/demo.sh) does exactly this on a throwaway cluster.

## Configuration

The BFF reads these environment variables. In the Helm chart they come from `ui.*` values.

| Variable | Purpose | Default |
|----------|---------|---------|
| `HIBERNATOR_API_URL` | Upstream `hibernator-api` URL, server-side only | `http://localhost:8090` |
| `BFF_PUBLIC_URL` | Browser-facing origin, used for the OAuth callback URL. Must have no path; see [Hosting Constraint](#hosting-constraint). | derived from request headers |
| `BFF_API_TOKEN_FILE` | File holding the ServiceAccount token (audience `hibernator-api`). Re-read as it nears expiry. | `/var/run/secrets/hibernator/api/token` |
| `BFF_SESSION_SECRET` | Key that signs the session cookie, at least 32 characters. Used by the BFF alone. | none, required |
| `BFF_SESSION_TTL_SECONDS` | Lifetime of the access cookie, at most `86400` | `300` in refresh mode, `900` in fixed mode (and best-effort fallback) |
| `BFF_VALKEY_ADDR` | Valkey address; setting it turns on refresh mode, see [Sessions and security](#sessions-and-security). Format: see [Valkey address](#valkey-address). The address may carry credentials. | unset (fixed mode) |
| `BFF_ENFORCE_SERVER_SESSION` | Refresh mode only. `true` enforces fail-closed 503 behavior when the session store is down and rejects sid-less cookies. `false` falls back to fixed-mode sign-in when the store is unreachable. | `false` |
| `BFF_SESSION_IDLE_TIMEOUT_SECONDS` | Refresh mode only. How long a session survives without a refresh. Not shorter than the access cookie lifetime. | `86400` (1 day) |
| `BFF_SESSION_MAX_AGE_SECONDS` | Refresh mode only. Absolute session lifetime from sign-in, at most `2592000` (30 days). Not shorter than the idle timeout. | `604800` (7 days) |
| `BFF_COOKIE_SECURE` | `true` or `false` to override the `Secure` cookie flag | `true` in production |
| `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET` | GitHub OAuth application | none |
| `GITHUB_BASE_URL`, `GITHUB_API_URL` | GitHub Enterprise Server endpoints | github.com |
| `GITLAB_CLIENT_ID`, `GITLAB_CLIENT_SECRET` | GitLab OAuth application | none |
| `GITLAB_BASE_URL` | Self-managed GitLab | gitlab.com |
| `BFF_BASE_PATH` | Runtime fallback for the public sub-path (for example `/hibernator`), used only when the gateway sends no `X-Forwarded-Prefix` header. It no longer affects the build; asset URLs come from the build argument `BFF_ASSET_PREFIX` (see [Serving under a sub-path](#serving-under-a-sub-path)). Must match `/[A-Za-z0-9._~/-]+`, no `//` or `..`. | unset (served at `/`) |
| `BFF_DEV_LOGIN` | `true` turns on [development sign-in](#development-sign-in). Refused in production. | off |
| `BFF_DEV_LOGIN_USERS` | Users offered by development sign-in | none |

A provider is offered on the sign-in page only when its client ID and secret are set.

### Auth proxy mode

When `AUTH_PROXY_ENABLED=true` the UI is stateless: the dashboard layout verifies the `Authorization: Bearer` token the proxy forwards, there are no cookies, session store or local sign-in, and the browser client sends `Accept: application/json` so the proxy answers an expired session with 401. A 401 then reloads the page so the proxy can send the browser through sign-in, at most twice per rolling five minutes (tracked in `sessionStorage`; without it there is no reload). Live streams (`EventSource`) cannot send `Accept`, so when one closes the UI probes `GET /api/auth/me` and reloads on 401 under the same limit. Sign out is a top-level navigation to `GET /api/auth/logout`, which redirects to `AUTH_PROXY_LOGOUT_URL`; `POST /api/auth/logout` answers `{ "redirectUrl": "<AUTH_PROXY_LOGOUT_URL>" }`. In auth-proxy mode a cross-site GET (`Sec-Fetch-Site: cross-site`) is not redirected to `AUTH_PROXY_LOGOUT_URL`; it is sent to the console root. If the JWKS endpoint cannot be reached (timeout, network error, non-200 or invalid key set) the UI does not treat the token as invalid: `/api/auth/me` answers 503 `{ "code": "unavailable" }`, the API proxy answers 503 `bff_unavailable`, and the dashboard shows an "Authentication service unavailable" panel with a Reload button. Only 401 triggers the sign-in reload, so an outage does not cause reload loops; keys already cached keep verifying tokens during the outage. The UI still calls the Hibernator API with its own ServiceAccount token from `BFF_API_TOKEN_FILE`. The `groups` claim must be a JSON array of strings (a string claim is not supported); any other type is rejected with 403. The groups reach the API as a comma-separated `X-Hibernator-Groups` header, because the API splits on commas only, so a group whose name contains a comma is dropped. So are empty or non-ASCII groups, groups over 256 characters, and groups beyond the first 200; the request still succeeds.

### Auth endpoints in every mode

- `GET /api/auth/me` answers 200 `{ "subject", "email", "groups" }` (all three keys always present: `email` is `""` and `groups` is `[]` when absent) with `Cache-Control: no-store` and never a `Set-Cookie`. AuthProxy mode reads the verified bearer token. Legacy mode reads the `hibernator_token` cookie with the same checks as the dashboard, including the rule that a cookie without a `sid` is refused when `BFF_ENFORCE_SERVER_SESSION=true`; when server sessions are enforced and a session store is configured it also checks that the `sid` still exists in the store (read-only, no sliding expiry), so a revoked session answers 401 even while its access token is unexpired, and an unreachable store answers 503 `session_store_unavailable`; it never refreshes or revokes anything. Errors: 401 `unauthorized` (no, invalid, expired or revoked credential), 403 `forbidden` (AuthProxy token without a usable identity), 503 `misconfigured` (invalid auth proxy or session configuration).
- `GET /api/auth/logout` ends the session and answers 302. Legacy mode revokes the server-side session (when there is one), clears the `hibernator_token`, `hibernator_refresh` and `hibernator_session_hint` cookies and redirects to the base-path root (`/` or the `X-Forwarded-Prefix` / `BFF_BASE_PATH` prefix followed by `/`). AuthProxy mode touches no cookie and redirects to `AUTH_PROXY_LOGOUT_URL`. `POST /api/auth/logout` does the same teardown and answers 200 `{ "redirectUrl" }` instead of redirecting (this replaces the earlier legacy 204). A failed revoke while `BFF_ENFORCE_SERVER_SESSION=true` answers 503 `session_store_unavailable` after the cookies are cleared. Logout is reachable by GET by design, as oauth2-proxy's `sign_out` is; the only effect is ending the caller's own session. A legacy GET carrying `Sec-Fetch-Site: cross-site` is the exception: it tears nothing down and only redirects to the root, so a third-party page cannot sign a user out (`same-origin`, `same-site`, `none` and a missing header are honoured; POST is unaffected). The revoke falls back to the `sid` in the refresh cookie when the access cookie yields none. The refresh cookie is scoped to `/api/auth` (prefixed with the base path) rather than to `/api/auth/refresh` alone, so the browser sends it to logout as well as to refresh; the side effect is that it is also sent to the other `/api/auth/*` routes, which never read it. Builds before this one set it on `/api/auth/refresh`; every clear (logout, failed refresh, fallback sign-in) expires it on the new path and on the old one(s), and every sign-in or rotation expires the old-path copy, so a browser ends up with a single `hibernator_refresh`. If both were ever sent, the refresh route uses the last one in the `Cookie` header, which is the shorter (new) path.
- The SPA signs out in both modes with a top-level navigation to `GET /api/auth/logout`.

| Variable | Description |
| --- | --- |
| `AUTH_PROXY_ENABLED` | Strictly `true` or `false` (case-insensitive); any other value stops startup. Unset means `false`. When `true`, `GITHUB_*`/`GITLAB_*` settings are ignored. |
| `AUTH_PROXY_JWKS_URL` | Required. `http(s)` URL of the JWKS that verifies the forwarded token. |
| `AUTH_PROXY_JWT_ISSUER` | Required. Expected `iss`. |
| `AUTH_PROXY_JWT_AUDIENCE` | Required. Expected `aud`. |
| `AUTH_PROXY_LOGOUT_URL` | Required. `http(s)` URL the logout endpoint redirects to. |
| `BFF_API_TOKEN_FILE` | ServiceAccount token file used for upstream API calls, as in the other modes. |

Missing or invalid `AUTH_PROXY_*` settings fail fast at startup rather than on the first request.

**Try it locally.** `make demo-ui-auth-proxy` runs the same demo as `make demo-ui`, but the UI runs in auth proxy mode behind a mock SSO gateway (`hack/dev-ui/auth-proxy-gateway/gateway.mjs`) on <http://localhost:3000>. The gateway serves a sign-in page for `demo-admin`, `alice`, `bob` and `carol`, signs short-lived JWTs and exposes `/_demo/rotate-key`, `/_demo/expire` and `/_demo/jwks-down?seconds=N` to exercise key rotation, session expiry and a JWKS outage. `DEMO_PREFIX=/hibernator make demo-ui-auth-proxy` serves the console under `/hibernator` with the prefix stripped and the `/_hibernator/*` asset route, as described below. The gateway is a mock for local use only, not for production.

> **Behind a path prefix?** If the gateway strips a prefix before forwarding, it needs a second route for the static assets (`/_hibernator/*`) or the page loads without JavaScript or CSS. See [Serving under a sub-path](#serving-under-a-sub-path).

### Serving under a sub-path

> **IMPORTANT for operators who deploy the console under a path prefix.** The gateway needs **two** routes, not one. If the asset route is missing, the HTML still loads (the sign-in card appears) but every script and stylesheet 404s, so the page has no JavaScript and no styling.

The image is built once and works under any prefix. The console itself is routed by prefix; the Next.js static assets live in a **fixed namespace**, `/_hibernator`, that does not depend on the prefix.

| Route | Match | Forward to | Gateway must |
| --- | --- | --- | --- |
| Console | `/<prefix>/*` (for example `/hibernator/*` or `/team-a/hibernator/*`) | the UI pod, port 3000 | strip `/<prefix>`; set `X-Forwarded-Prefix: /<prefix>` and **overwrite** any client-sent value (the UI trusts it) |
| Assets | `/_hibernator/*` | the same pod | nothing: no strip, no rewrite. The pod answers both `/_hibernator/_next/*` and `/_next/*` |

Details:

- **Why a fixed namespace:** Next.js bakes asset URLs into the HTML at build time, and a prefix chosen at deploy time cannot be baked into a prebuilt image. The HTML therefore always references `/_hibernator/_next/static/...`, whatever the console prefix, and one image serves every prefix. Next `basePath` is deliberately not used; the UI prefixes its own links, router navigation, API calls, event streams and cookies from `X-Forwarded-Prefix`, read per request.
- **Both stripped and unstripped asset routes work.** The pod rewrites `/_hibernator/_next/*` to `/_next/*` (and `/_hibernator/{icon.svg,favicon.ico,apple-icon.png}` to the root icon files), so a gateway may forward the path as is, or strip `/_hibernator` (then the pod sees `/_next/*` and `/icon.svg` directly).
- **Caching:** assets under `/_next/static/` have content-hashed names and are served `Cache-Control: public, max-age=31536000, immutable`. A gateway or CDN may cache them freely.
- **Auth:** the asset route can bypass `ext_authz`, oauth2-proxy or any other auth filter. The bundles hold no secrets (they are the same for every user), and the HTML that references them is still behind your auth. Whether to leave the route unauthenticated is your policy choice; if you do protect it, make sure the check can pass for a browser fetching a script tag (no interactive sign-in redirect).
- **No gateway** (port-forward, local `docker run`): nothing to configure; `/` and `/_hibernator/_next/*` both work.
- **Build argument `BFF_ASSET_PREFIX`** (default `/_hibernator`): `docker build --build-arg BFF_ASSET_PREFIX=/assets/hibernator ui/` changes the namespace (same path rules as `BFF_BASE_PATH`; an invalid value fails the build). `--build-arg BFF_ASSET_PREFIX=none` (or empty) disables it, so the HTML references `/_next/*` from the root; use that for plain standalone use at the root of a host, where no second route is wanted. `BFF_ASSET_PREFIX` is read at build time only; setting it on a running container does nothing.
- **Icons:** the favicon and touch icons are served from the fixed asset namespace (`/_hibernator/icon.svg`, `/_hibernator/favicon.ico` and `/_hibernator/apple-icon.png`) alongside `/_hibernator/_next/*`, so they bypass console auth/prefix rewrites and work behind any sub-path prefix. Direct root requests (`/icon.svg`, `/favicon.ico`, `/apple-icon.png`) are also served, and builds with `BFF_ASSET_PREFIX=none` fall back to the console base path.

Illustrative routes (adapt names, namespaces and filters to your gateway):

```yaml
# Gateway API (HTTPRoute): two rules, one backend.
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: hibernator-ui
spec:
  parentRefs: [{ name: my-gateway }]
  rules:
    - matches: [{ path: { type: PathPrefix, value: /team-a/hibernator } }]
      filters:
        - type: URLRewrite
          urlRewrite: { path: { type: ReplacePrefixMatch, replacePrefixMatch: / } }
        - type: RequestHeaderModifier
          requestHeaderModifier:
            set: [{ name: X-Forwarded-Prefix, value: /team-a/hibernator }]
      backendRefs: [{ name: hibernator-ui, port: 3000 }]
    - matches: [{ path: { type: PathPrefix, value: /_hibernator } }]   # assets, no rewrite
      backendRefs: [{ name: hibernator-ui, port: 3000 }]
```

```yaml
# Traefik (IngressRoute, with Middlewares in the same namespace).
apiVersion: traefik.io/v1alpha1
kind: Middleware
metadata: { name: hibernator-strip }
spec:
  stripPrefix: { prefixes: [/team-a/hibernator] }
---
apiVersion: traefik.io/v1alpha1
kind: Middleware
metadata: { name: hibernator-prefix }
spec:
  headers: { customRequestHeaders: { X-Forwarded-Prefix: /team-a/hibernator } }
---
apiVersion: traefik.io/v1alpha1
kind: IngressRoute
metadata: { name: hibernator-ui }
spec:
  routes:
    - match: PathPrefix(`/team-a/hibernator`)
      kind: Rule
      middlewares: [{ name: hibernator-strip }, { name: hibernator-prefix }]
      services: [{ name: hibernator-ui, port: 3000 }]
    - match: PathPrefix(`/_hibernator`)
      kind: Rule
      services: [{ name: hibernator-ui, port: 3000 }]
```

### Valkey address

`BFF_VALKEY_ADDR` takes the same address forms as the controller's `VALKEY_ADDR`: `valkey://user:password@host:port` (`valkeys://` turns on TLS). It also accepts `redis://` and `rediss://` (TLS) URLs, `user:password@host:port`, `host:port` and a bare host, and IPv6 hosts in brackets. The port defaults to `6379`. A path is the database number (`/2`; a trailing `/` or no path means `0`). Credentials may be percent-encoded. Anything else is rejected.

An address that cannot be parsed makes the pod not Ready: the readiness probe answers 503 `misconfigured` with the message `BFF_VALKEY_ADDR is not a valid Valkey address` (see [Readiness and invalid settings](#readiness-and-invalid-settings)). The message never quotes the address, which may hold a password. A blank or unset `BFF_VALKEY_ADDR` is not an error: it means fixed mode. A well-formed address whose server is unreachable does not affect readiness (see below).

### Readiness and invalid settings

`GET /api/auth/providers` doubles as the liveness and readiness probe. A misconfigured pod answers 503 `misconfigured`, logs the reason once, and never becomes Ready. The reason names the variable and never its value:

- `BFF_SESSION_SECRET is required`, or `BFF_SESSION_SECRET must be at least 32 characters`.
- `Invalid BFF_SESSION_TTL_SECONDS value` (not a positive integer) or `BFF_SESSION_TTL_SECONDS must be at most 86400`. The 86400-second upper bound on the access cookie lifetime applies in both fixed and refresh mode.
- `BFF_VALKEY_ADDR is not a valid Valkey address`, when a non-blank address cannot be parsed (see [Valkey address](#valkey-address)).
- Refresh mode only (`BFF_VALKEY_ADDR` set): `Invalid BFF_ENFORCE_SERVER_SESSION value` (must be `true` or `false`); `Invalid BFF_SESSION_IDLE_TIMEOUT_SECONDS value` or `Invalid BFF_SESSION_MAX_AGE_SECONDS value`; `BFF_SESSION_IDLE_TIMEOUT_SECONDS must not be shorter than BFF_SESSION_TTL_SECONDS`; `BFF_SESSION_MAX_AGE_SECONDS must be at most 2592000`; `BFF_SESSION_MAX_AGE_SECONDS must not be shorter than BFF_SESSION_IDLE_TIMEOUT_SECONDS`. In fixed mode these settings are not read.

A Valkey that is configured but unreachable does not fail readiness, so pods whose users hold a live access cookie keep serving.

### Hosting Constraint

The UI can be served from the root of its own host (`https://hibernator.example.com/`) or, through a gateway that strips the prefix and sends `X-Forwarded-Prefix`, under a path prefix such as `https://example.com/hibernator/`. The prefix case needs the extra asset route described in [Serving under a sub-path](#serving-under-a-sub-path). Next.js `basePath` is not used, so no prefix is fixed at build time.

Set `BFF_PUBLIC_URL` (`ui.publicUrl` in the chart) to the public origin. The OAuth callback is `<origin>/api/auth/callback/<provider>`.

## Sessions and security

A signed-in user holds a short-lived signed access cookie, `hibernator_token`. The BFF verifies it locally on every request and never calls Valkey for that. What happens when it expires depends on whether a Valkey address is configured.

### Fixed mode and refresh mode

- **Fixed mode** (`BFF_VALKEY_ADDR` unset). One cookie that lasts 900 seconds by default. Nothing renews it, so every user signs in again when it expires, and logout only clears the cookie in that browser: a copied cookie keeps working until it expires. `POST` and `GET /api/auth/refresh` answer 404 `refresh_disabled`.
- **Refresh mode** (`BFF_VALKEY_ADDR` set). The access JWT lasts 5 minutes by default (the `hibernator_token` cookie stays in the browser for the idle timeout so logout can still read its `sid` and revoke the session after the JWT expires). Sign-in also creates a server-side session in Valkey and sets two more cookies: `hibernator_refresh` (an `<sid>.<secret>` single-use refresh token, `httpOnly`, `Path=/api/auth`, or `<prefix>/api/auth` behind a gateway sub-path) and `hibernator_session_hint` (the value `1`, readable by the page, so the layout knows a refresh is worth trying). Before the access cookie expires, and when a request returns 401, the browser calls `POST /api/auth/refresh`; the BFF checks the refresh token against Valkey, **rotates it to a fresh secret**, and issues a new access cookie. A 15-second grace window lets two open tabs refreshing simultaneously both succeed without overwriting the newly rotated cookie; presenting any already-rotated token outside the grace window triggers reuse detection and **revokes the entire session**. A user who returns inside the idle window (1 day by default), with the tab open or after reopening the browser, is not asked to sign in. A session ends when it sits idle for `BFF_SESSION_IDLE_TIMEOUT_SECONDS`, when it reaches `BFF_SESSION_MAX_AGE_SECONDS` (7 days by default) after sign-in, or when it is revoked.

When Valkey is unreachable:

- **Best-effort (default, `BFF_ENFORCE_SERVER_SESSION=false`):** pods stay Ready, signed-in users keep working until their access cookie expires, a page load whose access cookie expired clears the hint and shows the sign-in card, sign-in falls back to a fixed-mode cookie (900 seconds by default unless `BFF_SESSION_TTL_SECONDS` is set; no refresh or server-side revoke), and logout clears cookies cleanly (302 on GET, 200 on POST). Background `POST /api/auth/refresh` returns 503 without clearing cookies so open tabs recover automatically if the store returns quickly.
- **Enforced (`BFF_ENFORCE_SERVER_SESSION=true`):** the BFF fails closed and never falls back to fixed mode. Sign-in, `POST`/`GET /api/auth/refresh`, and logout's revoke answer 503 `session_store_unavailable`, and sid-less cookies are rejected.

The session record is a Valkey hash at `hibernator:ui:sess:<sid>` holding the identity captured at sign-in (subject, email, groups), a SHA-256 hash of the current refresh secret (`rt`), the previous hash and grace deadline (`prev_rt`, `grace_until`), and a bounded history of rotated token hash prefixes (`used`) for reuse detection. The key expires on its own, and its TTL is never longer than the cap. The groups captured at sign-in are what every refresh re-issues; the identity provider is not asked again, so a change in group membership reaches the console at the next sign-in, within the cap.

### Security considerations

Assumption: the console is an internal service, reachable only from the organisation's network (or a VPN), served over TLS with `Secure` cookies, and used by people who authenticate through the organisation's GitHub or GitLab. The threats below are accepted on that basis. Tighten the lifetimes if the assumption does not hold.

**A copied refresh token triggers reuse revocation once both sides refresh.** Every refresh rotates the token (with a 15-second grace window for concurrent tabs); replaying an already-rotated token deletes the session in Valkey and signs out both attacker and user. While the legitimate user is idle (up to `BFF_SESSION_IDLE_TIMEOUT_SECONDS`), a stolen token is not detected until either side refreshes again. **A leaked `BFF_SESSION_SECRET` can mint sessions**: anyone holding it can sign an access cookie for any user and any groups, and this design does not mitigate that. Keep it in a Secret, restrict who can read it, and rotate it.

| Concern | Effect | Status | Mitigation |
|---|---|---|---|
| Copied access cookie (log, proxy, header capture) | Works until it expires | Bounded, 5 min | Short lifetime |
| **Copied refresh token (whole cookie jar: compromised device or browser)** | Works until the next refresh conflict; replay outside the 15 s grace window **revokes the entire session** | Mitigated by single-use rotation & reuse detection (exposure bounded by idle window if user never returns) | Lower `BFF_SESSION_IDLE_TIMEOUT_SECONDS` and `BFF_SESSION_MAX_AGE_SECONDS`; revoke the session manually |
| **Leaked `BFF_SESSION_SECRET`** | Anyone can mint an access cookie for any user and groups | Not mitigated by this design | Keep it in a Secret, restrict who reads it, rotate it |
| **Trusted UI ServiceAccount (`apiServer.auth.trustedServiceAccount`)** | Anyone who holds a token for this SA (via pod compromise or K8s `serviceaccounts/token`) can send `X-Hibernator-*` headers and impersonate any user/group to `hibernator-api` | Trust boundary (authenticating-proxy pattern) | Dedicate the SA exclusively to the UI, tighten `serviceaccounts/token` and `pods/portforward` RBAC, and add a NetworkPolicy restricting `hibernator-api:8090` ingress to UI pods |
| Valkey is a trust anchor | Whoever can write `hibernator:ui:sess:*` can create sessions | Operator responsibility | ACL, NetworkPolicy, authentication, TLS to Valkey; never expose it |
| Open SSE streams after revoke or expiry | A stream opened during a valid session keeps running | Not mitigated | Planned follow-up: re-check long streams |
| Group membership changes at the provider | Reach the console only at the next sign-in, within the cap | Accepted | Lower `BFF_SESSION_MAX_AGE_SECONDS` |
| Valkey not configured | One 15-minute cookie, logout does not revoke a copied cookie | Today's behavior | Configure Valkey |
| Session store configured but down | By default (`BFF_ENFORCE_SERVER_SESSION=false`), sign-in falls back to a fixed cookie; with `BFF_ENFORCE_SERVER_SESSION=true`, fails closed with 503 | Configurable (best-effort default, fail-closed opt-in) | Set `BFF_ENFORCE_SERVER_SESSION=true` if strict revocation is mandatory; ensure store availability |
| Cookies without `Secure` (`BFF_COOKIE_SECURE=false`) | Cookies travel in clear over HTTP | Local development only | Leave the default in production |

### Valkey access control

The session store is a trust anchor, because the BFF trusts the identity it reads from it. On a Valkey shared with the controller and `hibernator-api`, use ACLs: a BFF user limited to `~hibernator:ui:*`, and the other users denied that pattern. This is guidance, not enforcement.

A Valkey ACL key pattern only allows, so "denied" means the other users list the patterns they do use and leave `hibernator:ui:*` out, and the `default` user (all keys, no password) is switched off. The controller and `hibernator-api` use the keys `hibernator:view*` and `hibernator:exec:*` and the pub/sub channels `hibernator:*`. For example:

```
# BFF: the session keys and nothing else. No pub/sub channels, no other commands.
ACL SETUSER hibernator-ui on >BFF-PASSWORD ~hibernator:ui:* -@all +eval +hmget +hget +hset +del +pexpire +time +info
# Controller and hibernator-api: their own keys and channels, not hibernator:ui:*.
ACL SETUSER hibernator on >CONTROLLER-PASSWORD ~hibernator:view* ~hibernator:exec:* &hibernator:* +@all -@dangerous
ACL SETUSER default off
```

The BFF user's command list is the whole set the session store runs, tested against `valkey/valkey:8`: two atomic Lua scripts (`EVAL`) that call `TIME`, `HMGET`, `HSET`, `DEL` and `PEXPIRE`, plus `DEL` on revoke (`+hget` is kept for compatibility). `INFO` is the driver's connection check; without it the driver logs a warning on every connect but works. The scripts run `HSET`, so the user needs `+hset` as well as `+eval`. Adjust the controller user to the keys and commands your deployment uses. Pair the ACL with a NetworkPolicy and TLS to Valkey, and never expose Valkey outside the cluster.

### Recommended production setup

| Setting | Default | Recommended | Why |
|---|---|---|---|
| `BFF_VALKEY_ADDR` | unset (fixed 15-min cookie) | Set via Secret with TLS (`valkeys://` or `rediss://`) + ACL limited to `~hibernator:ui:*` | Cuts stolen access-cookie exposure to 5 min, enables logout/operator revocation and reuse-detection rotation, keeps credentials out of manifests, and prevents untrusted writers from forging sessions. |
| `BFF_ENFORCE_SERVER_SESSION` | `false` (best-effort fallback) | `false` for ephemeral/best-effort caches; `true` where strict revocation is mandatory | `false` keeps the console usable during transient store outages via fixed-cookie fallback; `true` fails closed (`503`) so no unrevocable session is ever issued. |
| `BFF_SESSION_TTL_SECONDS` / `IDLE_TIMEOUT` / `MAX_AGE` | `300` / `86400` (1d) / `604800` (7d) | Defaults for internal/VPN use; tighten idle (`1800`–`14400`) and cap (`28800`–`86400`) for stricter environments | Access TTL bounds post-revoke latency; idle bounds unattended stolen refresh token window; max cap bounds IdP group staleness. |
| `BFF_SESSION_SECRET` | required (≥ 32 chars) | External Secret shared across replicas, tight RBAC | Anyone reading the key can mint access cookies directly; external Secret avoids regeneration on Argo CD/`helm template` renders. |
| `BFF_PUBLIC_URL` & `BFF_COOKIE_SECURE` | `Secure=true` in prod | Explicit `https://...` origin on its own host; keep `Secure=true` | Prevents spoofed proxy headers in OAuth callbacks and CSRF `Origin` checks, and protects cookies in transit. |

### Operations

- **Valkey data loss or failover:** affected users get 401 and sign in once. A single Valkey without persistence is acceptable.
- **Turning refresh mode on:** with `BFF_ENFORCE_SERVER_SESSION=false` (default), existing sid-less cookies stay valid until they expire (then users sign in into refresh mode). With `BFF_ENFORCE_SERVER_SESSION=true`, sid-less cookies are rejected at once and every user signs in once.
- **Rotating `BFF_SESSION_SECRET`:** the next request refreshes into a cookie signed with the new key.
- **Valkey outage, and page loads:** with Valkey configured but unreachable, pods stay Ready and signed-in users keep working until their access cookie expires (5 minutes by default). By default (`BFF_ENFORCE_SERVER_SESSION=false`), a page navigation that hits the refresh bounce (`GET /api/auth/refresh`) clears the hint and redirects back to the sign-in card so the user can sign in with a fixed fallback cookie; background `POST /api/auth/refresh` returns 503 without clearing cookies. With `BFF_ENFORCE_SERVER_SESSION=true`, `GET /api/auth/refresh` answers with a 503 JSON error instead of redirecting and leaves the hint intact so reloading works as soon as Valkey returns.
- **Revoking a session by hand:** delete the key `hibernator:ui:sess:<sid>`. The refresh token stops working at once and the access cookie within its lifetime. The `sid` is the `sid` claim in the `hibernator_token` JWT and the part before the dot in the `hibernator_refresh` cookie (`<sid>.<secret>`); it is 22 characters. To find sessions, list the keys and read the subject of each (listing needs `SCAN`, which the BFF user above does not have, so use an operator account):

  ```bash
  valkey-cli -u "$BFF_VALKEY_ADDR" --scan --pattern 'hibernator:ui:sess:*'
  valkey-cli -u "$BFF_VALKEY_ADDR" HGET hibernator:ui:sess:<sid> sub
  ```

  To take the `sid` from a copied access cookie instead, decode the middle part of the JWT, then delete:

  ```bash
  SID=$(printf '%s' "$HIBERNATOR_TOKEN" | cut -d. -f2 | tr '_-' '/+' | base64 -d 2>/dev/null | jq -r .sid)
  valkey-cli -u "$BFF_VALKEY_ADDR" DEL "hibernator:ui:sess:$SID"
  ```

  `DEL` returns `1` when the session existed. Any Valkey user with `DEL` on `hibernator:ui:*` can do this, including the BFF user from the ACL above. A stream that is already open keeps running until it ends.
- **Logs:** session created, refresh denied, refresh token reuse detected, and revoke failed are logged with the `sid` only, never tokens, hashes or cookies.

## Development Sign-In

To work on the UI without registering an OAuth application, list the users to offer:

```bash
BFF_DEV_LOGIN=true
BFF_DEV_LOGIN_USERS="github:demo-admin,github:alice=team:acme/dev|org:acme"
```

The sign-in page then shows a "Continue as ..." button per user. Each entry is `subject`, or `subject=group|group` to put the user in groups, using the same subjects the OAuth providers produce, so the access policy matches as it would for a real login. Choosing a user makes the BFF create a normal session for them. `hibernator-api` still authenticates the BFF and applies the access policy, so you see exactly what that user would see.

It is a development tool:

- It is off unless `BFF_DEV_LOGIN` is exactly `true`, and it only signs in users named in `BFF_DEV_LOGIN_USERS`.
- The BFF refuses it when `NODE_ENV=production`, which the container image uses. The sign-in page shows an error and no buttons. The Helm chart has no value for it.
- Anyone who can open the page can sign in as any listed user, so keep it to `localhost`.

## Scripts

| Command | What it does |
|---------|--------------|
| `npm run dev` | Development server |
| `npm run build` | Production build (standalone output, used by the Dockerfile) |
| `npm run typecheck` | TypeScript check |
| `npm run lint` | ESLint |
| `npm test` | Unit tests (Vitest) |
| `npm run generate:api` | Regenerate `src/lib/api/schema.d.ts` from the OpenAPI contract |

## The API Contract

`../api/openapi/v1/openapi.yaml` is the source of truth for both sides. After changing it, regenerate the Go and TypeScript code and commit both:

```bash
make generate-openapi        # from the repository root
npm run generate:api         # from ui/
```

CI fails when either generated file is out of date.

The target parameters form reads each executor's JSON Schema from `GET /api/v1/executors`. The schemas are generated from `pkg/executorparams` and embedded in the API. After changing a parameter struct or `pkg/executorparams/catalog.go`, run `make generate-executor-schemas` and commit `pkg/executorparams/schemas/`. The UI tests read those files too, so they fail if the form and the schemas disagree.

## Container Image

```bash
docker build -f Dockerfile -t hibernator-ui .
```

The image runs the Next.js standalone server on port 3000 as a non-root user. Releases publish it as `ghcr.io/ardikabs/hibernator-ui`.
