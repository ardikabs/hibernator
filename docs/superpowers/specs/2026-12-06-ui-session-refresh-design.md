# Console session: short access cookie, server-side refresh (design)

Status: updated 2026-12-06 — single-use rotating refresh tokens (15 s multi-tab grace window + reuse detection), 1-day idle / 7-day cap (30-day max), and best-effort session store fallback (opt-in fail-closed via `BFF_ENFORCE_SERVER_SESSION=true`).
Size: a project (BFF auth, client, chart, docs, one new dependency).

## Intent and why

A console user signs in through GitHub or GitLab and the BFF (`ui/`, Next.js) issues one signed
cookie, `hibernator_token`, valid for 15 minutes (`BFF_SESSION_TTL_SECONDS`). Nothing renews it, so
every user signs in again 15 minutes after login however busy they are, and logout only clears the
cookie in that browser: a copied cookie keeps working until it expires. Making the cookie live longer
would make a stolen cookie more useful.

Goal: a short-lived access cookie that the BFF renews through a refresh token the server can revoke.
A copied access cookie is useful for minutes, logout and operators really end a session, and an
active user is not signed out before the cap.

## Goals

- Access cookie lifetime of 5 minutes by default. An active user is not asked to sign in again
  before the absolute cap (7 days by default, configurable up to 30 days).
- A single-use, rotating refresh token the server can revoke, that expires after 1 day without use,
  and never lives past the cap. A 15-second grace window handles concurrent multi-tab refreshes;
  replaying an already-rotated token outside the grace window revokes the entire session.
- Valkey stays optional and best-effort by default. Refresh mode turns on when `BFF_VALKEY_ADDR` is
  set; if Valkey is unreachable, sign-in falls back to a fixed-mode cookie unless
  `BFF_ENFORCE_SERVER_SESSION=true` enforces fail-closed 503 behavior.
- Works with 2 or more UI replicas and no sticky sessions. `hibernator-api` is unchanged.
- A user who returns inside the idle window, with the tab still open or after reopening the browser,
  is not asked to sign in.
- The documentation states the security trade-offs plainly (see "Security considerations").

## Non-goals

- Re-checking the identity provider at refresh. The groups captured at sign-in are what a refresh
  re-issues. The cap bounds how stale they get.
- "Sign out everywhere", an admin revoke command, or a session list.
- Checking Valkey on every API call. A revoked session's access cookie works until it expires.
- Closing live SSE streams when a session is revoked or expires. A stream authenticates when it
  connects and keeps running until it ends.
- Protection against a leaked `BFF_SESSION_SECRET`. It can still mint access cookies.
- Any change to `hibernator-api`, its auth, Casbin, or `openapi.yaml`.

## Anti-goals

- The refresh token is never readable by page JavaScript, and is sent only to `/api/auth/refresh`.
- A Valkey outage must never forge or escalate access, and never silently falls back when
  `BFF_ENFORCE_SERVER_SESSION=true`.
- No token, hash or cookie value in logs or error bodies.

## Constraints

- The session secret and the session store belong to the BFF alone. `hibernator-api` reads neither.
- Existing cookie names, `sameSite`/`secure` rules (`isSecureCookie`) and `sanitizeReturnTo` stay.
- The existing test suite (573 tests) passes unchanged when no Valkey is configured.
- Existing readiness semantics: a pod is not Ready when its session configuration is invalid.
- The `ui/` package gains exactly one dependency, a Valkey-capable Redis client (`ioredis`).

## Approaches considered

| | Idea | Why not |
|---|---|---|
| A | Two stateless cookies, refresh cookie path-scoped | No revocation. A copied refresh cookie works until the cap with nothing to cut it off. |
| B | Short access JWT plus a rotating refresh token with reuse detection | Most secure, but rotation brings a Lua script, a grace window, two-tab races and the heaviest tests. Detection, not revocation, is what it adds. |
| **B-lite** | **Short access JWT plus a fixed, server-side, revocable refresh token** | **Chosen.** Revocation, idle timeout and cap for much less machinery. |
| C | Re-authenticate through the provider on expiry | A full-page redirect loses in-page state. |
| D | One opaque session id looked up in Valkey on every request | Simplest, but makes Valkey a hard dependency of every API call, and a copied cookie stays valid as long as the attacker keeps using it. |
| E | Longer JWT plus a deny-list (the Argo CD model) | A copied cookie lives hours, and revocation depends on every request checking the list. |

Industry placement: this is the shape identity providers use (a short access token and a refresh
token bound to a server-side session with idle and max timeouts), implemented in a BFF.

## Design

### Mode

`loadSessionConfig` derives the mode from the environment: refresh mode when `BFF_VALKEY_ADDR` is set
and non-empty, otherwise fixed mode.

- **Fixed mode** (no Valkey address): exactly today's behavior. One cookie, 900 s default, no refresh
  or hint cookie, `POST` and `GET /api/auth/refresh` answer 404 `refresh_disabled`, and the client
  treats that as "not available".
- **Refresh mode — best-effort (default, `BFF_ENFORCE_SERVER_SESSION=false`):** single-use rotating refresh
  tokens backed by Valkey. If Valkey is unreachable: sign-in falls back to a fixed-mode cookie
  (900 s default unless `BFF_SESSION_TTL_SECONDS` is explicitly set, no `sid`, stale refresh/hint
  cookies cleared), `GET /api/auth/refresh` clears the hint and redirects to `returnTo` so the user
  can sign in via fallback, `POST /api/auth/logout` clears all cookies and returns 204, and `POST
  /api/auth/refresh` returns 503 without clearing cookies. `readSession` accepts sid-less fallback
  cookies.
- **Refresh mode — enforced (`BFF_ENFORCE_SERVER_SESSION=true`):** fail-closed. If Valkey cannot be reached,
  sign-in, `POST`/`GET /api/auth/refresh` and logout's revoke answer 503 `session_store_unavailable`.
  They never fall back to fixed mode, and `readSession` rejects sid-less cookies.

### Cookies

| Cookie | Content | Path | Flags | Lifetime |
|---|---|---|---|---|
| `hibernator_token` (existing) | Signed JWT, today's claims plus `sid` (refresh mode) | `/` | httpOnly, sameSite=lax, secure per `isSecureCookie` | JWT `exp` = access TTL; cookie `Max-Age` = idle timeout in refresh mode (so logout still receives `sid` after expiry), access TTL in fixed mode / fallback |
| `hibernator_refresh` | `<sid>.<secret>`, secret is 256 random bits | `/api/auth/refresh` | httpOnly, sameSite=lax, secure as above | idle timeout |
| `hibernator_session_hint` | the value `1`, no secret | `/` | not httpOnly, sameSite=lax, secure as above | idle timeout |

The refresh cookie is `lax`, not `strict`, on purpose. A link from chat or email reaches the console
as a cross-site navigation, and a `strict` cookie is withheld from every request in that redirect
chain, including the layout's bounce to `GET /api/auth/refresh`, so the user would see the sign-in
card despite a valid session. `lax` is still withheld from cross-site POSTs, the forgeable request;
the POST route adds its own header and Origin check.

The hint exists only so the page layout, which cannot see the path-scoped refresh cookie, knows a
refresh is worth trying. It is cleared whenever a refresh fails or the user signs out. Every cookie is
set and cleared with its own `path`.

### Session record

`hibernator:ui:sess:<sid>` is a Valkey hash. `sid` is 128 random bits.

| Field | Meaning |
|---|---|
| `sub`, `email`, `groups` | Identity from sign-in (groups as JSON) |
| `created` | Seconds, from the Valkey clock (`TIME`) |
| `rt` | SHA-256 of the current refresh secret |
| `prev_rt` | SHA-256 of the immediately-previous refresh secret (for multi-tab grace) |
| `grace_until` | Milliseconds (Valkey `TIME` + 15 000 ms) during which `prev_rt` still succeeds without rotating |
| `used` | Bounded comma-separated 32-hex prefixes of rotated secrets (up to 1024) for reuse detection |

The key's TTL is `min(idle timeout, created + max age - now)`, reset on every refresh and never
longer than the cap. Nothing needs a cleanup job.

### Store operations

- **create** (OAuth callback and dev login): write the record, return `{ sid, refreshToken }`.
- **refresh** (refresh token): parse `<sid>.<secret>` and run an atomic Lua script (`ROTATE_SCRIPT`):
  - **Matches `rt`:** rotate to a fresh 256-bit secret (`prev_rt = rt`, `rt = newHash`,
    `grace_until = nowMs + 15000`, append prefix to `used`), extend TTL within cap, return
    `{ ok: true, sid, identity, refreshToken }`.
  - **Matches `prev_rt` inside `grace_until`:** extend TTL within cap, return
    `{ ok: true, sid, identity }` with `refreshToken` omitted so the concurrent tab does not
    overwrite the newer rotated cookie in the browser jar.
  - **Matches `prev_rt` past `grace_until` or any entry in `used`:** reuse detected — delete the
    session key atomically and return `{ ok: false, reason: "reused", sid }`.
  - **Unknown/wrong secret (never issued):** return `{ ok: false, reason: "invalid" }` without
    touching the record, so a leaked `sid` cannot be used to DoS a user's session.
- **revoke** (`sid`): delete the record.

Any Valkey failure raises `SessionStoreUnavailableError`. Invalid input never throws.

### BFF routes (`ui/src/app/api/auth/`)

- `callback/[provider]` and `login/dev`: in refresh mode, create the session, then set the access
  cookie (with `sid`), the refresh cookie and the hint cookie.
- `POST refresh` (new): requires the refresh cookie, header `X-Requested-With: hibernator` and a
  same-origin `Origin`. On success sets a new access cookie, re-sets the refresh and hint cookies so
  their idle lifetime slides, and returns `{ "expiresAt": <ISO time> }`. Invalid clears the refresh and
  hint cookies and answers 401 `unauthorized`. Store unreachable answers 503 and clears nothing.
- `GET refresh?returnTo=` (new): the page-load bounce. Same session logic, `returnTo` through
  `sanitizeReturnTo`. Top-level cross-site navigations (`Sec-Fetch-Mode: navigate`) are allowed
  without an Origin check; cross-site non-navigation requests (e.g. subresource `<img>` loads) are
  rejected with 403 and no `Set-Cookie` headers so another site cannot clear the visitor's cookies.
  Success redirects to `returnTo` with fresh cookies. Failure clears the hint and redirects to
  `returnTo`.
- `POST logout`: in refresh mode reads `sid` from the access JWT, accepting an expired one whose
  signature is valid, revokes it, and clears all three cookies. If the revoke fails the cookies are
  still cleared and the response is 503, so the existing sign-out UI shows its error.

### Proxy and layout

- The proxy (`lib/proxy/upstream.ts`, `upstream-auth.ts`) is unchanged: it verifies the access cookie
  locally and never touches Valkey. In refresh mode `readSession` also requires `sid`, so cookies
  issued before the change are rejected once.
- The dashboard layout renders the app when the access cookie is valid. When it is missing or expired
  and the hint cookie is present (refresh mode), it redirects to `GET /api/auth/refresh?returnTo=` with
  the current path and query. With no hint it renders the sign-in card, so an anonymous visitor is
  never bounced and the bounce cannot loop.

### Client (`ui/src/`)

- `createBrowserApiClient` gets an `openapi-fetch` middleware. On a 401 it makes one single-flight
  `POST /api/auth/refresh` per tab and retries the original request once. A 404 `refresh_disabled`
  or a failed refresh lets the 401 reach the page as today.
- A `SessionKeeper` client component in the dashboard shell refreshes about 60 seconds before the
  access cookie expires, and again on `visibilitychange` to visible and on `online` when less than 60
  seconds remain. It learns the expiry from the layout (`SessionPrincipal.expiresAt`) and from each
  refresh response. It does nothing in fixed mode.
- The fleet stream (`fleet-events-context.tsx`) and the log viewer (`live-log-viewer.tsx`), on an
  `EventSource` that closed (the browser does not retry a 401), try one refresh and reconnect once.
  Streams that are still open stay open.

### Configuration

| Setting | Env | Chart value | Default |
|---|---|---|---|
| Access cookie lifetime | `BFF_SESSION_TTL_SECONDS` (exists) | `ui.session.ttlSeconds` (empty default so app default applies) | 300 in refresh mode, 900 in fixed mode / fallback |
| Idle timeout | `BFF_SESSION_IDLE_TIMEOUT_SECONDS` | `ui.session.idleTimeoutSeconds` | 86400 (1 day) |
| Absolute cap | `BFF_SESSION_MAX_AGE_SECONDS` | `ui.session.maxAgeSeconds` | 604800 (7 days) |
| Valkey address, may carry credentials | `BFF_VALKEY_ADDR` | `ui.session.valkey.addr`, or `ui.session.valkey.existingSecret` with `secretKey` | unset |
| Enforce server sessions (fail closed) | `BFF_ENFORCE_SERVER_SESSION` | `ui.session.enforceServerSession` | `false` (best-effort fallback) |

Bounds: the access TTL is at most 86400 seconds (1 day), the cap at most 2592000 (30 days). Idle must
not be shorter than the access TTL and the cap must not be shorter than idle. Violations fail
`sessionConfigProblem`, so the pod is not Ready. A Valkey that is configured but unreachable does not
fail readiness: pods with live access cookies keep serving. The idle, cap and required settings are
read in refresh mode only.

The key prefix is fixed at `hibernator:ui:`.

### Valkey access control

The session store is a trust anchor, because the BFF trusts the identity it reads from it. On a Valkey
shared with the controller and API, use ACLs: a BFF user limited to `~hibernator:ui:*`, and the other
users denied that pattern. The documentation gives an example. This is guidance, not enforcement.

### Operations notes

- Valkey outage: sign-in and refresh return 503. Signed-in users keep working until their access
  cookie expires, at most 5 minutes. Nobody gains access.
- Valkey data loss or failover: affected users get 401 and sign in once. A single Valkey without
  persistence is acceptable.
- Deploy: with Valkey configured, existing cookies have no `sid`, so every user signs in once.
- Rotating `BFF_SESSION_SECRET`: the next request refreshes into a cookie signed with the new key.
- Revoking by hand: delete the key `hibernator:ui:sess:<sid>`. The refresh token stops working at once
  and the access cookie within its lifetime.
- Logging: session created, refresh denied and revoke failed are logged with `sid` only (never the
  subject's tokens, hashes or cookies).

## Security considerations (to appear in the documentation)

Assumption: the console is an internal service, reachable only from the organisation's network (or a
VPN), served over TLS with `Secure` cookies, and used by people who authenticate through the
organisation's GitHub or GitLab. The threats below are accepted on that basis. Tighten the lifetimes
if the assumption does not hold.

| Concern | Effect | Status | Mitigation |
|---|---|---|---|
| Copied access cookie (log, proxy, header capture) | Works until it expires | Bounded, 5 min | Short lifetime |
| **Copied refresh token (whole cookie jar: compromised device or browser)** | The attacker refreshes for as long as they keep using it, up to the cap, and **nothing detects it** | **Accepted.** Longer than today's 15 min in this case | Lower `idleTimeoutSeconds` and `maxAgeSeconds`; revoke the session; rotation can be added later |
| Leaked `BFF_SESSION_SECRET` | Anyone can mint an access cookie for any user and groups | Not mitigated by this design | Keep it in a Secret, restrict who reads it, rotate it |
| Valkey is a trust anchor | Whoever can write `hibernator:ui:sess:*` can create sessions | Operator responsibility | ACL, NetworkPolicy, authentication, TLS to Valkey; never expose it |
| Open SSE streams after revoke or expiry | A stream opened during a valid session keeps running | Not mitigated | Planned follow-up: re-check long streams |
| Group membership changes at the provider | Reach the console only at the next sign-in, within the cap | Accepted | Lower `maxAgeSeconds` |
| Valkey not configured | One 15-minute cookie, logout does not revoke a copied cookie | Today's behavior | Configure Valkey |
| Valkey configured but down | No sign-in or refresh. Never a fallback to fixed mode | Fails closed | Valkey availability |
| Cookies without `Secure` (`BFF_COOKIE_SECURE=false`) | Cookies travel in clear over HTTP | Local development only | Leave the default in production |

## Left to the builder

- The exact Valkey commands for create, refresh and revoke, including whether an atomic script is
  needed to extend the TTL without passing the cap.
- File layout (`lib/auth/session-store.ts`, the refresh route, `SessionKeeper`) and how the layout
  learns the current path for the bounce (Next server components cannot read it directly).
- How the 401 middleware retries a request with a body (clone before sending).
- The exact `Origin` / `Sec-Fetch-Site` rule for `POST /api/auth/refresh`.
- How the UI logs. Use the existing convention if there is one.

## Tests the plan must contain

- Session store: create, refresh, revoke; idle expiry slides; the cap is never exceeded; a mismatch
  does not revoke; unavailable store raises `SessionStoreUnavailableError`; against real Valkey too
  (skipped when `TEST_VALKEY_ADDR` is unset).
- Routes: create sets three cookies; refresh success, invalid, 503, 404 in fixed mode; the POST
  rejects a missing header or a foreign Origin; logout with an expired access cookie still revokes;
  logout 503 still clears cookies.
- Layout and client: hint present and access expired redirects to the bounce, no hint shows the
  sign-in card, and the bounce never loops or redirects off-site; a 401 triggers one refresh and one
  retry; a failed refresh surfaces the 401; fixed mode makes no refresh attempt.
- Config: invalid combinations fail readiness; unset Valkey keeps today's defaults and the existing
  suite passes unchanged.

## Documentation deliverables

- `ui/README.md`: configuration table and a "Sessions and security" section containing the
  considerations table above.
- `ui/.env.example`: the new variables, commented.
- Chart: `values.yaml` (new values and the empty TTL default), the UI deployment template (env,
  with the Valkey address from a Secret), and the chart README (narrative in
  `hack/CHART_README.md.gotmpl`, tables regenerated) including the Valkey ACL example.
