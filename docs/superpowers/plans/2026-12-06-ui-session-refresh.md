# Console session refresh Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A 5-minute access cookie renewed through a server-side, revocable refresh token kept in Valkey, enabled only when `BFF_VALKEY_ADDR` is set.

**Architecture:** The BFF (`ui/`) owns a `SessionStore` (Valkey, or an in-memory fake in tests). Auth routes create, refresh and revoke sessions and set three cookies (access JWT with `sid`, path-scoped opaque refresh token, a non-secret hint). The proxy still verifies the access cookie locally. The layout bounces a returning user through `GET /api/auth/refresh`; the browser client refreshes on a 401 and on a timer.

**Tech Stack:** Next.js 15 route handlers, `jose`, `openapi-fetch`, vitest, `ioredis` (new), Helm chart in `charts/hibernator`.

**Spec:** `docs/superpowers/specs/2026-12-06-ui-session-refresh-design.md`. Read it first: the cookie table, the store operations, the route behaviors, the config table and the security section are binding.

## Global Constraints

- Work only under `ui/`, `charts/hibernator/`, `hack/CHART_README.md.gotmpl` and `docs/`. No Go code, no `openapi.yaml`.
- Do NOT `git commit`, `git add`, branch or push. Leave every change in the working tree (AGENTS.md: never auto-commit).
- Never run `test/e2e/...`.
- One new dependency only: `ioredis`, added to `ui/package.json` and `ui/package-lock.json` (Task 2 only).
- Cookie names and paths are fixed: `hibernator_token` (path `/`), `hibernator_refresh` (path `/api/auth/refresh`), `hibernator_session_hint` (path `/`).
- Env names are fixed: `BFF_VALKEY_ADDR`, `BFF_SESSION_IDLE_TIMEOUT_SECONDS`, `BFF_SESSION_MAX_AGE_SECONDS`, `BFF_SESSION_TTL_SECONDS`.
- Defaults: access 300 s in refresh mode and 900 s in fixed mode, idle 1800, cap 28800. Bounds: access ≤ 86400, cap ≤ 604800, idle ≥ access, cap ≥ idle.
- Key prefix `hibernator:ui:`; record key `hibernator:ui:sess:<sid>`.
- No token, secret, hash or cookie value in a log line or an error body.
- With no Valkey configured, the existing 573 tests pass unchanged and behavior is byte-identical to today.
- Verify with `cd ui && npx vitest run && npm run typecheck && npm run lint` (all three green before reporting DONE).

## Review Focus

- An anonymous visitor with no hint cookie is never redirected to the bounce, and the bounce cannot loop (failure clears the hint).
- The bounce `returnTo` cannot leave the origin.
- Refresh with Valkey down answers 503 and does not clear cookies; an invalid token answers 401 and clears the refresh and hint cookies.
- Logout works with an expired access cookie (signature checked, expiry ignored) and still clears every cookie when the revoke fails.
- The TTL is never extended past `created + max age`, and a hash mismatch never deletes a session.
- Fixed mode: no extra cookies, the refresh routes answer 404 `refresh_disabled`, the client makes no refresh attempt.
- A configured Valkey is never silently ignored: no fallback to fixed mode when it is unreachable.

---

### Task 1: Config, session JWT and cookie helpers

**Files:**
- Modify: `ui/src/lib/auth/session.ts`, `ui/src/lib/auth/cookies.ts`, `ui/src/lib/auth/readiness.ts` (only if needed)
- Test: `ui/src/lib/auth/__tests__/session.test.ts`, `ui/src/lib/auth/__tests__/readiness.test.ts`, a new `ui/src/lib/auth/__tests__/cookies.test.ts` if none exists

**Interfaces:**
- Produces, `session.ts`:
  - `SessionConfig` gains `idleTimeoutSeconds: number`, `maxAgeSeconds: number`, `valkeyAddr?: string`.
  - `loadSessionConfig(env)`: reads the four env names, applies defaults and bounds from Global Constraints, throws a message naming the variable (never its value) on violation.
  - `refreshEnabled(config: SessionConfig): boolean` is true iff `valkeyAddr` is non-empty.
  - `issueSession(identity, config, sid?: string)`: adds a `sid` claim when given.
  - `SessionPrincipal` gains `sid?: string`; `readSession` returns it, and **throws when `refreshEnabled(config)` and the token has no `sid`**.
  - `readSessionIgnoringExpiry(token, config): Promise<{ subject: string; sid?: string }>`: verifies signature, issuer, audience and algorithm but not `exp`.
- Produces, `cookies.ts`: `REFRESH_COOKIE_NAME`, `SESSION_HINT_COOKIE_NAME`, `REFRESH_COOKIE_PATH`; `buildRefreshCookieOptions(idleSeconds, secure?)`; `buildHintCookieOptions(idleSeconds, secure?)` (httpOnly false); `buildClearedCookieOptions(secure?, path = "/")`. `CookieOptions` stays the shared shape.
- Consumes: nothing.

- [ ] **Step 1: Write failing tests** for: defaults per mode (300 vs 900), each bound violation, the idle/cap ordering rule, `refreshEnabled`, `sid` round trip, `readSession` rejecting a sid-less token in refresh mode but accepting it in fixed mode, `readSessionIgnoringExpiry` accepting an expired token with a good signature and rejecting a bad signature, and the three cookie option builders (path, httpOnly, sameSite `lax`, maxAge, secure flag).
- [ ] **Step 2: Run them to see them fail** (`cd ui && npx vitest run src/lib/auth`).
- [ ] **Step 3: Implement** the interfaces above in `session.ts` and `cookies.ts`. Keep fixed-mode output identical.
- [ ] **Step 4: Run the full UI suite, typecheck and lint.** Leave changes uncommitted.

---

### Task 2: Session store

**Files:**
- Create: `ui/src/lib/auth/session-store.ts`, `ui/src/lib/auth/__tests__/session-store.test.ts`, `ui/src/lib/auth/__tests__/session-store.valkey.test.ts`
- Modify: `ui/package.json`, `ui/package-lock.json` (add `ioredis`)

**Interfaces:**
- Produces, `session-store.ts`:
  - `type SessionIdentity = { subject: string; email?: string; groups: string[] }`
  - `type SessionTimes = { idleSeconds: number; maxAgeSeconds: number }`
  - `interface SessionStore { create(identity, times): Promise<{ sid: string; refreshToken: string }>; refresh(refreshToken: string, times): Promise<{ ok: true; sid: string; identity: SessionIdentity } | { ok: false }>; revoke(sid: string): Promise<void> }`
  - `class SessionStoreUnavailableError extends Error`: thrown for any Valkey failure, never for invalid input.
  - `createMemorySessionStore(opts?: { now?: () => number }): SessionStore` for tests.
  - `createValkeySessionStore(opts: { addr: string; keyPrefix?: string }): SessionStore & { close(): Promise<void> }`.
  - `resolveSessionStore(config: SessionConfig): SessionStore | null`: null when `refreshEnabled` is false; otherwise a process-wide singleton for the address.
- Consumes: `SessionConfig`, `refreshEnabled` from Task 1 (type-only for `resolveSessionStore`; if Task 1 has not landed, define the call against the interface in this plan).

- [ ] **Step 1: Write failing tests against the memory store** and a shared contract suite run against both stores: create then refresh returns the identity; a wrong secret, an unknown sid and a malformed token return `{ ok: false }` and leave the session usable; revoke makes refresh fail; refresh slides the idle expiry; refresh never extends past `maxAgeSeconds`; two concurrent refreshes of one token both succeed; groups and email round trip. The Valkey run is `describe.skipIf(!process.env.TEST_VALKEY_ADDR)`.
- [ ] **Step 2: Run them to see them fail.**
- [ ] **Step 3: Add `ioredis`** (`cd ui && npm install ioredis`), then implement both stores. Refresh token is `<sid>.<secret>`, sid 128 random bits, secret 256 random bits, both base64url; store `SHA-256(secret)` and compare in constant time. The Valkey store uses the clock of the Valkey server (`TIME`) for `created` and caps the TTL at `created + maxAge - now`. Wrap every Valkey error in `SessionStoreUnavailableError`, with no address or credential in the message.
- [ ] **Step 4: Unavailable-store test:** point the Valkey store at a closed port and assert `SessionStoreUnavailableError` on create, refresh and revoke, with no credential in `message`.
- [ ] **Step 5: Run the full UI suite, typecheck and lint.** Leave changes uncommitted.

---

### Task 3: Auth routes

**Files:**
- Modify: `ui/src/app/api/auth/callback/[provider]/route.ts`, `ui/src/app/api/auth/login/dev/route.ts`, `ui/src/app/api/auth/logout/route.ts`
- Create: `ui/src/app/api/auth/refresh/route.ts`
- Test: next to each existing route test, or `__tests__` beside the new route (follow the repo's existing route-test convention)

**Interfaces:**
- Consumes (Tasks 1 and 2): `loadSessionConfig`, `refreshEnabled`, `issueSession(..., sid)`, `readSessionIgnoringExpiry`, cookie constants and builders, `resolveSessionStore`, `SessionStoreUnavailableError`, plus existing `sanitizeReturnTo`, `resolvePublicOrigin`, `isSecureCookie`.
- Produces: route behavior exactly as the spec's "BFF routes" section: `POST /api/auth/refresh` returns 200 `{ "expiresAt": <ISO> }`, 401 `{code:"unauthorized"}`, 503 `{code:"session_store_unavailable"}`, 404 `{code:"refresh_disabled"}`; `GET /api/auth/refresh?returnTo=` redirects 302; logout 204 or 503.

- [ ] **Step 1: Write failing route tests** using the memory store: callback and dev login set three cookies in refresh mode and exactly one in fixed mode; `POST refresh` success, missing `X-Requested-With`, foreign `Origin`, invalid token (401 and cleared cookies), store unavailable (503, nothing cleared), and 404 in fixed mode; `GET refresh` success redirect, failure redirect with hint cleared, and an off-site `returnTo` neutralised by `sanitizeReturnTo`; logout with an expired access cookie revokes, logout with a failing store clears cookies and answers 503, logout in fixed mode unchanged.
- [ ] **Step 2: Run them to see them fail.**
- [ ] **Step 3: Implement** the routes. The access cookie carries the `sid`; the refresh route re-sets the refresh and hint cookies on success so their idle lifetime slides. Log a failure with `sid` only if the repo has a logging convention; otherwise skip logging.
- [ ] **Step 4: Run the full UI suite, typecheck and lint.** Leave changes uncommitted.

---

### Task 4: Layout bounce and client refresh

**Files:**
- Modify: `ui/src/app/(dashboard)/layout.tsx`, `ui/src/lib/api/client.ts`, `ui/src/components/dashboard-shell.tsx`, `ui/src/components/fleet-events-context.tsx`, `ui/src/components/live-log-viewer.tsx`
- Create: `ui/src/components/session-keeper.tsx`, `ui/src/lib/auth/refresh-client.ts`, and tests beside them (`__tests__`)

**Interfaces:**
- Consumes (Task 1): `REFRESH`-related names are not needed by the client; it needs `SESSION_HINT_COOKIE_NAME`, `refreshEnabled`, `SessionPrincipal.expiresAt`. Consumes the route contract of Task 3 only over HTTP (`POST /api/auth/refresh` with header `X-Requested-With: hibernator`).
- Produces, `refresh-client.ts`: `refreshSession(fetchImpl?: typeof fetch): Promise<{ ok: true; expiresAt: Date } | { ok: false; reason: "disabled" | "unauthorized" | "unavailable" }>`, single-flight per page, and it remembers `disabled` for the page's life.

- [ ] **Step 1: Write failing tests:** `refreshSession` single-flight and the three failure reasons; the `openapi-fetch` middleware refreshes once on a 401 and retries the original request once, leaves a 401 alone after `disabled` or a failed refresh, and never retries twice; `SessionKeeper` schedules about 60 s before expiry, refreshes on `visibilitychange` and `online` when under 60 s remain, and does nothing when refresh is disabled; the stream components try one refresh and one reconnect after the stream closes.
- [ ] **Step 2: Run them to see them fail.**
- [ ] **Step 3: Implement.** Layout: with a missing or expired access cookie, the hint present and refresh mode on, redirect to `/api/auth/refresh?returnTo=<current path and query>` (Next server components cannot read the path directly; add a small `middleware.ts` or equivalent that exposes it, matching only dashboard pages, never `/api/*` or static assets). No hint renders the sign-in card exactly as today. Pass `expiresAt` and the mode to `SessionKeeper` through `DashboardShell`.
- [ ] **Step 4: Verify no loop:** a test where the bounce target (a failed refresh clears the hint) renders the sign-in card on the next request.
- [ ] **Step 5: Run the full UI suite, typecheck and lint.** Leave changes uncommitted.

---

### Task 5: Chart and documentation

**Files:**
- Modify: `charts/hibernator/values.yaml`, `charts/hibernator/templates/ui-deployment.yaml`, `hack/CHART_README.md.gotmpl`, `charts/hibernator/README.md` (regenerate with the repo's helm-docs, `make helm-docs` or `bin/helm-docs-*`; if it cannot run, edit the generated tables by hand to match the format exactly and say so), `ui/README.md`, `ui/.env.example`; add a `charts/hibernator/ci/` values file only if the chart's lint setup needs one.

**Interfaces:**
- Consumes: the config table and security section of the spec (binding wording).
- Produces: chart values `ui.session.ttlSeconds` (default `""`, no env var set when empty), `ui.session.idleTimeoutSeconds`, `ui.session.maxAgeSeconds` (both default `""`), `ui.session.valkey.addr` (default `""`), `ui.session.valkey.existingSecret` (default `""`), `ui.session.valkey.secretKey` (default `"valkey-addr"`); env vars as in Global Constraints, `BFF_VALKEY_ADDR` from the Secret key when `existingSecret` is set, else from `addr`, else not set.

- [ ] **Step 1: Render before editing:** `helm template` the chart with default values and with `ui.session.valkey.addr=valkey.example:6379`; save the default render for comparison.
- [ ] **Step 2: Edit values and template.** Default render must differ from today's only in the `BFF_SESSION_TTL_SECONDS` env (no longer set). Render again with Valkey by address, by existing Secret, and with both unset.
- [ ] **Step 3: Write the docs.** `ui/README.md`: update the configuration table and add a "Sessions and security" section containing the spec's considerations table and its internal-service assumption, the fixed-mode versus refresh-mode behavior, and how to revoke a session by hand. `ui/.env.example`: the new variables, commented. Chart narrative: the Valkey setting, the ACL example (a BFF user limited to `~hibernator:ui:*` and the other users denied it), and a pointer to the security section. State the two highlights in bold in the READMEs: a copied refresh token is not detected, and a leaked signing key can mint sessions.
- [ ] **Step 4: Run** `helm lint charts/hibernator` and the chart's existing CI values if any; run `cd ui && npm run lint` for doc-adjacent files. Leave changes uncommitted.
