# Web UI P1 MVP (`feat/webui`) — Code Review Homework

- **Date:** 2026-12-01
- **Branch:** `feat/webui`
- **Scope:** Cross-layer audit across Go backend (`cmd/controller/app`, `internal/api/*`, `internal/streaming/pubsub`, `internal/scheduler`), OpenAPI contract (`api/openapi/v1`), Next.js BFF & frontend (`ui/`), and Helm / Docker / `Makefile` packaging (`charts/hibernator`, `hack/dev-ui`).
- **Status:** All items fixed (beads epic hib-ihu, closed 2026-12-01). Follow-ups: hib-g9g (deferred minors), hib-uks (upcoming projection phantom transitions).

---

## Summary Checklist

### Critical
- [x] **C1.** Fix live runner log streaming end-to-end (`execution-id://` prefix mismatch & broken `jobRef` fallback)
- [x] **C2.** Fix `BFF_JWT_ALG=HS256` crash in `ui/src/lib/auth/jwt.ts` (breaks default Helm deployment)
- [x] **C3.** Fix asymmetric JWT verification (`RS256`/`ES256`/`EdDSA`) Node.js crash in `ui/src/lib/auth/jwt.ts`

### High
- [x] **H1.** Stop dumping all cluster ConfigMaps into Valkey in `status_board.go` & narrow ConfigMap informer cache
- [x] **H2.** Fix cross-resource Casbin AuthZ check in `/api/v1/stream/events` (`shouldDeliverFleetEvent`)
- [x] **H3.** Require `exp` claim (`jwt.WithExpirationRequired()`) in `JWTVerifier.Verify` to prevent immortal tokens & 60s revocation bypass
- [x] **H4.** Enforce D9 controller isolation in `--mode=all` so API server errors do not terminate controller manager
- [x] **H5.** Fix D10 & CRD mutation safety gaps (`spec.executionOverride` wipe in UI, label/annotation clobbering, stale `LabelPlan`, cache-lag `DELETE` race, optimistic concurrency)
- [x] **H6.** Fix `apiserver-deployment.yaml` `livenessProbe` (point to `:8081/healthz`; add `timeoutSeconds: 5` on `:8090/api/v1/healthz` readiness probe)
- [x] **H7.** Align OAuth2 group claim prefixes (`team:`/`org:`/`group:`) with Helm Casbin policy examples in `values.yaml`
- [x] **H8.** Add `ui/.dockerignore` and root `.dockerignore`
- [x] **H9.** Add `ignore ./ui` to `go.mod` (and exclude `/ui/` in `Makefile` `UNIT_TEST_PKGS`) so `ui/node_modules/flatted/golang` is not swept into Go tooling
- [x] **H10.** Sync `charts/hibernator/README.md` with `hack/CHART_README.md.gotmpl` for `helm-docs` CI
- [x] **H11.** Add `hibernator-ui` Docker build target (`Makefile`) and release/latest CI image publishing

### Medium
- [x] **M1.** Remove `app.kubernetes.io/part-of` fallback from `getTeamLabel()` in `ui/src/lib/views/status-board.ts`
- [x] **M2.** Handle transient Valkey startup failures gracefully & reflect configured-but-unavailable Valkey in `/api/v1/healthz`
- [x] **M3.** Fix epoch TOCTOU race in `loadStatusBoardSnapshot` / `ValkeyViewCache.Set`
- [x] **M4.** Cap JSON request body size (`http.MaxBytesReader`) & multiplex Valkey fleet event SSE subscription per API replica
- [x] **M5.** Suppress informer startup/resync storms in `internal/api/server/watch.go`
- [x] **M6.** Subscribe `PlanDetailPage` to `useFleetEvents()` & avoid unmounting `LiveLogViewer` on refresh
- [x] **M7.** Do not open live-only SSE log streams on completed historical cycles in `PlanDagView`
- [x] **M8.** Fix `datetimeLocalToRfc3339()` UTC parsing for non-zero seconds in `ExceptionForm`
- [x] **M9.** Support `X-Forwarded-Proto` / `X-Forwarded-Host` for OAuth callback origin when `BFF_PUBLIC_URL` is unset
- [x] **M10.** Debounce & cancel superseded requests on Timeline and Upcoming pages
- [x] **M11.** Fix local dev `--mode=all` friction (webhook cert requirement in `hack/dev-ui/compose.yaml` + in-process log pub/sub bridge when Valkey is unset)

### Low
- [x] **L1.** Client form validation alignment (`leadTime` only on `suspend`, `retries <= 10`, `HH:MM` / `start !== end`)
- [x] **L2.** `ListExceptions` `?state=Pending` should match exceptions whose `status.state` is still `""`
- [x] **L3.** Fix `ComputeUpcomingEvents` future-exception jump & `deriveEventCause` window check
- [x] **L4.** Tighten `apiserver-rbac.yaml` (remove unused `pods`/`jobs`), `ui-deployment.yaml` (`automountServiceAccountToken: false`), `ui/Dockerfile` (`adduser -G nodejs`), pin `oapi-codegen@v2.9.0`
- [x] **L5.** Defense-in-depth & minor UX polish (reject `role:` JWT claims in `casbin.go`, configurable `RevocationFailClosed`, `/api/v1/me` deny-aware scope, `returnTo` on Sign In, 401 session-expired action, `LiveLogViewer` closed-state message, connector `<select>` namespace match, proxy null-body/abort hardening)

---

## Detailed Findings

### Critical

#### C1. Live Runner Log Streaming Broken End-to-End (`execution-id://` Prefix Mismatch & Broken `jobRef` Fallback)
- **Files:**
  - `internal/provider/processor/plan/state/state_execution.go:462-464, 618-621`
  - `internal/provider/processor/plan/state/utils.go:208`
  - `internal/streaming/server/service.go:569-578`
  - `internal/api/server/convert.go:258-272`
  - `internal/api/server/stream.go:358-364`
  - `internal/api/auth/middleware.go:140, 183-214`
  - `ui/src/components/plan-dag-view.tsx:241-254`
  - `ui/src/components/live-log-viewer.tsx:77`
  - `ui/src/lib/proxy/upstream.ts:45-48`
- **Problem:**
  1. The controller stores `status.executions[i].logsRef = "execution-id://" + execID`, whereas `service.go:577` publishes runner logs/progress/completion to Valkey channel `hibernator:exec:<ns>:<plan>:<execID>` (without the prefix).
  2. `convert.go:267` copies `LogsRef` verbatim and exposes no normalized `executionId` field on `ExecutionStatus`.
  3. `resolveExecutionLogId()` in `plan-dag-view.tsx:245-247` returns `logsRef` without stripping `execution-id://`, producing `/api/v1/stream/logs/{ns}/{plan}/execution-id%3A%2F%2F<execID>`.
  4. `upstream.ts:45-48` (`validatePathSegments`) rejects decoded segments containing `/` with `400 Bad Request`. Even if bypassed, Go's `path.Clean` in `middleware.go:140` collapses `//` into `/`, yielding 6 segments and failing `classifyRoute` with `403 Forbidden`, and `stream.go:364` would subscribe to the wrong channel.
  5. The `jobRef` fallback (`plan-dag-view.tsx:248-252`) extracts the Kubernetes Job name (`runner-<plan>-<target>-<rand>`), which never equals `executionID` (`<plan>-<target>-<unixTs>`).
- **Recommended Fix:**
  - Add optional `executionId` to `ExecutionStatus` in `api/openapi/v1/openapi.yaml`, regenerate Go/TS types, and populate it in `convert.go` using `strings.TrimPrefix(ex.LogsRef, wellknown.ExecutionIDLogPrefix)`.
  - Normalize `executionId = strings.TrimPrefix(executionId, wellknown.ExecutionIDLogPrefix)` in `stream.go:358`.
  - Update `resolveExecutionLogId()` in `plan-dag-view.tsx` to prefer `exec.executionId` or strip `execution-id://` from `logsRef`, and remove the `jobRef` fallback.

#### C2. Default Helm `ui.jwt.alg: "HS256"` Crashes BFF Auth Out-of-the-Box
- **Files:**
  - `charts/hibernator/values.yaml:376-377`
  - `charts/hibernator/templates/ui-deployment.yaml:60-61`
  - `ui/src/lib/auth/jwt.ts:38, 54-61, 82-90, 159-161`
- **Problem:**
  - Helm defaults `ui.jwt.alg: "HS256"` and always injects `BFF_JWT_ALG="HS256"` into `hibernator-ui`.
  - `loadJwtConfigFromEnv()` checks `BFF_JWT_ALG` only against `SUPPORTED_ASYMMETRIC_ALGS` (`RS256`, `EdDSA`, `ES256`) and throws `Error("Unsupported BFF_JWT_ALG: HS256")`.
  - Every OAuth2 callback crashes with `502 oauth_exchange_failed`, and `(dashboard)/layout.tsx` catches and returns `null`, making login impossible on default Helm installs.
- **Recommended Fix:**
  - Accept `"HS256"` in `BFF_JWT_ALG` (`JwtAlg`), validate alg/key compatibility in `resolveSigningConfig()` and `verifyBffJwt()`, and add unit tests in `ui/src/lib/auth/__tests__/jwt.test.ts` covering `BFF_JWT_ALG=HS256`.

#### C3. Asymmetric JWT Verification (`RS256`/`ES256`/`EdDSA`) Always Crashes in Node.js (Infinite Login Loop)
- **Files:**
  - `ui/src/lib/auth/jwt.ts:109-117`
  - `ui/src/app/(dashboard)/layout.tsx:12-25`
  - `charts/hibernator/templates/ui-deployment.yaml:68-82`
  - `ui/.env.example:9-11`
- **Problem:**
  - Neither Helm nor `.env.example` sets `BFF_JWT_PUBLIC_KEY` for asymmetric mode — only `BFF_JWT_PRIVATE_KEY` is provided.
  - `resolveVerifyKey()` executes `crypto.createPrivateKey(config.privateKeyPem).export({ type: "spki", format: "pem" })`. In Node.js, calling `.export({ type: "spki" })` on a private `KeyObject` always throws `ERR_INVALID_ARG_VALUE`.
  - `readSignedInPrincipal()` swallows the error and returns `null`, trapping users permanently on the Sign In screen.
- **Recommended Fix:**
  - Derive the public key via `crypto.createPublicKey(config.privateKeyPem).export({ type: "spki", format: "pem" })`.
  - Add unit tests in `ui/src/lib/auth/__tests__/jwt.test.ts` verifying `RS256`, `ES256`, and `EdDSA` with only `privateKeyPem` configured.

---

### High

#### H1. All Cluster ConfigMaps Dumped into Valkey & Unfiltered Informer Cache
- **Files:**
  - `internal/api/server/status_board.go:114-133`
  - `internal/api/server/watch.go:171-177`
  - `charts/hibernator/templates/apiserver-rbac.yaml:41-43`
- **Problem:**
  - `loadStatusBoardSnapshot` runs `s.client.List(ctx, &cms)` without any label selector, copies every `ConfigMap` in the cluster (including `kube-system`, `hibernator-rbac-cm`, app configs) with full `Data`/`BinaryData` into `snap.ConfigMaps`, and writes the entire JSON blob to Valkey.
  - `watch.go:171` registers an unfiltered cluster-wide `&corev1.ConfigMap{}` informer holding every cluster ConfigMap in RAM.
- **Recommended Fix:**
  - Filter `status_board.go:115` with `client.HasLabels{wellknown.LabelPlan}` (stamped by all restore ConfigMap writers) and retain only matching restore ConfigMaps.
  - Scope the controller-runtime `ConfigMap` cache in `cmd/controller/app/app.go` (`cache.Options.ByObject`) so only restore ConfigMaps (and the RBAC ConfigMap) are cached in memory.

#### H2. SSE `/api/v1/stream/events` Enforces `ResourceStatusBoard` on Exceptions & Connectors
- **Files:**
  - `internal/api/server/stream.go:345-355`
  - `internal/api/server/watch.go:60-100`
- **Problem:**
  - `shouldDeliverFleetEvent` unconditionally evaluates `ResourceStatusBoard` for all resource kinds.
  - Users granted `statusboard:get` on `*/*` but denied `exceptions:get` or `connectors:get` still receive exception/connector SSE events (leaking namespaces and names). Conversely, plan-scoped users with `statusboard:get` on `team-a/app` and `exceptions:get` on `team-a/*` never receive exception updates.
- **Recommended Fix:**
  - Dispatch on `ev.ResourceKind`: `HibernatePlan` -> `ResourceStatusBoard`, `ScheduleException` -> `ResourceExceptions`, `CloudProvider`/`K8SCluster` -> `ResourceConnectors`, unknown/nil -> `false`.

#### H3. JWT Verifier Omits `jwt.WithExpirationRequired()` (Immortal Tokens & 60s Revocation Bypass)
- **Files:**
  - `internal/api/auth/jwt.go:139-166`
  - `internal/api/server/server.go:270-279`
- **Problem:**
  - Without `jwt.WithExpirationRequired()`, `golang-jwt/jwt/v5` accepts tokens with no `exp` claim forever.
  - Revoking such a token clamps TTL to 1 minute (`server.go:272-274`), allowing the revoked token to become valid again after 60 seconds.
  - Tokens missing `jti` are silently skipped by `RevokeAuthToken` while returning `204 No Content`.
- **Recommended Fix:**
  - Add `jwt.WithExpirationRequired()` to `jwt.ParseWithClaims` options, and reject empty `jti` on `/api/v1/auth/revoke` (or require `jti` in `Verify`).

#### H4. D9 Controller Isolation Violation in `--mode=all`
- **Files:**
  - `cmd/controller/app/app.go:243-249, 402-405`
  - `internal/api/server/server.go:136-163`
- **Problem:**
  - Adding `apiSrv` directly via `mgr.Add(apiSrv)` causes any API listener/startup error to cancel `mgr.Start` and kill the controller reconcilers, webhooks, and runner streaming server in `--mode=all`.
- **Recommended Fix:**
  - In `ModeAll`, wrap `apiSrv` in a runnable that logs errors and surfaces degraded status on `/api/v1/healthz` without returning fatal errors to `mgr.Start`.

#### H5. D10 GitOps Enforcement & CRD Mutation Safety Gaps
- **Files:**
  - `internal/api/server/plans.go:186-202, 239`
  - `internal/api/server/exceptions.go:190-209, 244`
  - `ui/src/components/exception-form.tsx:102-151, 252-267`
- **Problems:**
  1. **Silent `spec.executionOverride` wipe (`exception-form.tsx`):** Editing any existing `ScheduleException` drops `spec.executionOverride` because the form neither renders nor preserves it.
  2. **Wholesale label & annotation clobbering (`plans.go`, `exceptions.go`):** `PUT` replaces `Labels` and `Annotations` wholesale, wiping controller-internal `hibernator.ardikabs.com/*` annotations (`suspended-at-phase`, `retry-at`, `suspend-until`, `suspend-reason`) and existing labels on `naked` objects (e.g., `managed-by: hibernator-cli`). `POST`/`PUT` also do not reject user-supplied GitOps ownership markers or privileged control annotations (`override-action`, `retry-now`, `revert`, `restart`, `fresh`).
  3. **Stale `hibernator.ardikabs.com/plan` label (`exceptions.go:192-207`):** Updating `spec.planRef.name` leaves `wellknown.LabelPlan` pointing to the old plan when `req.Metadata == nil` or `Labels == nil`.
  4. **Cache-lag `DELETE` race (`plans.go:239`, `exceptions.go:244`):** `DELETE` reads from the informer cache and does not pass `client.Preconditions{UID, ResourceVersion}`, allowing deletion of an object just adopted by GitOps before cache sync.
  5. **No optimistic concurrency on `PUT`:** `UpdateObjectMetadata` has no optional `resourceVersion`, so concurrent edits silently overwrite each other.
- **Recommended Fix:**
  - Preserve `executionOverride` in `ExceptionForm` (omit with warning if type changes to `suspend`).
  - Preserve existing ownership labels on `naked` objects and controller-internal annotations on `PUT`; reject GitOps markers and privileged control annotations from API payloads; always sync `wellknown.LabelPlan = spec.PlanRef.Name` in `UpdateException`.
  - Pass `client.Preconditions{UID: &existing.UID, ResourceVersion: &existing.ResourceVersion}` on `Delete` (or verify ownership via `mgr.GetAPIReader()`).
  - Add optional `resourceVersion` on `UpdateObjectMetadata` and enforce `409 Conflict` on mismatch.

#### H6. `apiserver-deployment.yaml` Liveness Probe Timeout vs Valkey Ping & Cache Sync
- **Files:**
  - `charts/hibernator/templates/apiserver-deployment.yaml:68-70, 79-90`
  - `internal/api/server/server.go:166-197`
- **Problem:**
  - `livenessProbe` targets `:8090/api/v1/healthz` with Kubernetes' default `1s` timeout, while `GetHealthz` runs up to `2s` Valkey pings and `:8090` does not bind until controller-runtime caches finish syncing. A stalled Valkey or slow initial cache sync can CrashLoop healthy pods.
- **Recommended Fix:**
  - Point `livenessProbe` at `path: /healthz`, `port: health` (`:8081`).
  - Keep `readinessProbe` at `path: /api/v1/healthz`, `port: http` (`:8090`) with `timeoutSeconds: 5`.

#### H7. Casbin Group Claim Prefix Mismatch (`providers.ts` vs Helm `values.yaml`)
- **Files:**
  - `ui/src/lib/auth/providers.ts:232, 244, 250, 327, 333`
  - `charts/hibernator/values.yaml:311-312`
- **Problem:**
  - `providers.ts` emits `org:<org>`, `team:<org>/<slug>` (GitHub), `group:<full_path>` (GitLab), and user subjects `github:<login>` / `gitlab:<username>`.
  - `values.yaml:311-312` shows `# g, github:my-org/dev-team, role:dev-team`, which never matches any JWT `groups` claim.
- **Recommended Fix:**
  - Update `values.yaml` (and chart docs) examples to `# g, team:my-org/dev-team, role:dev-team`, `# g, team:my-org/platform-admins, role:admin` (and note `org:<org>`, `group:<gitlab-path>`, `github:<user>`).

#### H8. Missing `ui/.dockerignore` and Root `.dockerignore`
- **Files:** `ui/Dockerfile:10-11`, `Dockerfile:11`
- **Problem:**
  - In `ui/Dockerfile`, `COPY . .` runs after `COPY --from=deps /app/node_modules ./node_modules`. Without `ui/.dockerignore`, host `ui/node_modules` (macOS SWC binaries) overwrites Alpine `node_modules` and leaks `ui/.env.local` / `ui/.next` into Docker builds.
  - Root `Dockerfile` also sends `ui/node_modules`, `.git`, `bin/`, and `.coverage` into the Go build context.
- **Recommended Fix:**
  - Add `ui/.dockerignore` (`node_modules`, `.next`, `.env*`, `!.env.example`, `tsconfig.tsbuildinfo`, `coverage`) and root `.dockerignore` (`.git`, `bin`, `.coverage`, `ui/node_modules`, `ui/.next`, `ui/.env*`, `website/site`).

#### H9. `go.mod` Missing `ignore ./ui` (Third-Party Go File Inside `ui/node_modules`)
- **Files:** `go.mod:1-3`, `Makefile:48, 108, 112, 125, 132`
- **Problem:**
  - `ui/node_modules/flatted/golang/pkg/flatted/flatted.go` has no nested `go.mod`, so `./...` sweeps it into `go test`, `go fmt`, `go vet`, `golangci-lint` (`fix: true`), and coverage calculation.
- **Recommended Fix:**
  - Add `ignore ./ui` to `go.mod` (Go 1.25+ directive; repo targets Go 1.26.0) and exclude `|/ui/` in `Makefile` `UNIT_TEST_PKGS`.

#### H10. `charts/hibernator/README.md` Out of Sync with `hack/CHART_README.md.gotmpl` (`helm-docs` CI)
- **Files:** `charts/hibernator/README.md`, `hack/CHART_README.md.gotmpl`, `charts/hibernator/values.yaml`, `.github/workflows/helm.yaml:52-61`
- **Problem:**
  - Hand-edited sections (`Installation with Web UI & API Server`, `Runner Job resources`) and manual value table edits will fail `.github/workflows/helm.yaml`'s `helm-docs` check and be overwritten on regeneration.
- **Recommended Fix:**
  - Move manual sections into `hack/CHART_README.md.gotmpl`, add `# @default -- See values.yaml` on `apiServer.rbacPolicy.policyCSV`, and regenerate `charts/hibernator/README.md` via `helm-docs`.

#### H11. No Image Build / Publish Pipeline for `ghcr.io/ardikabs/hibernator-ui`
- **Files:** `charts/hibernator/values.yaml:346-350`, `Makefile:270-284`, `.github/workflows/release.yaml`, `.github/workflows/latest.yaml`
- **Problem:**
  - `ui.enabled=true` references `ghcr.io/ardikabs/hibernator-ui:<appVersion>`, which is not built by `Makefile` or release workflows.
- **Recommended Fix:**
  - Add `UI_IMG` / `docker-build-ui` in `Makefile` and a matching UI build/publish job in `.github/workflows/release.yaml` and `.github/workflows/latest.yaml`.

---

### Medium

#### M1. `getTeamLabel()` Falls Back to `app.kubernetes.io/part-of`
- **Files:** `ui/src/lib/views/status-board.ts:42-50`, `internal/api/server/status_board.go:252`
- **Problem:** Because D11 stamps `app.kubernetes.io/part-of: hibernator` on all plans, every plan without an explicit `team` label gets labeled `team: hibernator`.
- **Fix:** Check only `hibernator.ardikabs.com/team` and `team`.

#### M2. Transient Valkey Startup Failure Permanently Disables Backends & Reports `healthz: ok/disabled`
- **Files:** `cmd/controller/app/app.go:487-527, 566-579`, `internal/api/server/server.go:166-197`
- **Problem:** If Valkey is briefly unavailable at startup, controller streaming and API server permanently fall back to no-op/in-memory and `/api/v1/healthz` falsely reports `ok`/`disabled`.
- **Fix:** Track `valkeyConfigured` so `/api/v1/healthz` reports `degraded`/`unavailable` when configured but disconnected, and support lazy/background reconnection.

#### M3. TOCTOU Epoch Race in `loadStatusBoardSnapshot` / `ValkeyViewCache.Set`
- **Files:** `internal/api/server/status_board.go:96-135`, `internal/api/server/cache.go:107-139`
- **Problem:** `Set` reads the current epoch *after* listing K8s, so a concurrent mutation bumping the epoch can cause stale data to be cached under the new epoch for 30s.
- **Fix:** Read epoch before listing and write via `SetForEpoch(ctx, epoch, key, data, ttl)`.

#### M4. Unbounded JSON Request Bodies & 1-to-1 Valkey Connection Per SSE Client
- **Files:** `internal/api/server/server.go:298-306`, `internal/api/server/stream.go:219-240`
- **Problem:** `decodeJSON` has no body size limit; `ValkeyStreamBus.SubscribeFleetEvents` opens a separate Valkey `Receive` connection per connected browser tab on the same `hibernator:fleet:events` channel.
- **Fix:** Wrap `r.Body` with `http.MaxBytesReader` (e.g. 1 MiB) and multiplex `hibernator:fleet:events` through one Valkey subscriber goroutine per `ValkeyStreamBus`.

#### M5. Informer Resync & Startup Broadcast Storm in `watch.go`
- **Files:** `internal/api/server/watch.go:102-133, 171-177`
- **Problem:** `UpdateFunc` ignores `oldObj.GetResourceVersion() == newObj.GetResourceVersion()`, and `AddFunc` emits cache bumps and SSE events for every pre-existing object during initial cache sync.
- **Fix:** Skip no-op `ResourceVersion` updates and suppress `AddFunc` cache bumps / fleet SSE broadcasts until `inf.HasSynced()` is true (still loading the RBAC ConfigMap on initial sync).

#### M6. `PlanDetailPage` Ignores Fleet SSE & Unmounts `LiveLogViewer` on Refresh
- **Files:** `ui/src/app/(dashboard)/plans/[namespace]/[name]/page.tsx:25-93, 150-159`
- **Problem:** Active plan runs don't live-update DAG/readiness state, and manual Refresh sets `loading=true` which unmounts `LiveLogViewer` and drops buffered logs.
- **Fix:** Subscribe to `useFleetEvents()` and refresh in place (`refreshing` state, keeping `loading` for initial empty load only).

#### M7. Completed Execution History Exposes `"Tail Logs"` Against Live-Only SSE Endpoint
- **Files:** `ui/src/components/plan-dag-view.tsx:344-354`, `internal/api/server/stream.go:358-408`
- **Problem:** Clicking `"Tail Logs"` on a completed historical cycle subscribes to a live-only pub/sub channel that will never emit events in P1.
- **Fix:** Display `executionId` without opening a dead SSE subscription on finished historical cycles (or mark as live-only in P1).

#### M8. `datetimeLocalToRfc3339()` Falls Back to Local Timezone on Non-Zero Seconds
- **Files:** `ui/src/components/exception-form.tsx:50-66`
- **Problem:** Inputs like `2026-12-01T10:00:30` produce invalid `...:00Z` and fall back to `new Date(trimmed)` in local browser timezone instead of UTC.
- **Fix:** Parse with an explicit regex (`YYYY-MM-DDTHH:mm` -> append `:00Z`; `YYYY-MM-DDTHH:mm:ss(.sss)?` -> append `Z`) without local-TZ fallback.

#### M9. OAuth Callback Origin Ignores `X-Forwarded-Proto` / `X-Forwarded-Host`
- **Files:** `ui/src/app/api/auth/login/[provider]/route.ts:20-30`, `ui/src/app/api/auth/callback/[provider]/route.ts:90, 97`
- **Problem:** Behind an Ingress with unset `BFF_PUBLIC_URL`, Next.js standalone resolves `request.url` to `http://0.0.0.0:3000`.
- **Fix:** Resolve origin from `BFF_PUBLIC_URL` -> `x-forwarded-proto` + `x-forwarded-host` -> `host` -> `request.url`.

#### M10. Unthrottled Keystroke Fetches Without `AbortController` on Timeline & Upcoming Pages
- **Files:** `ui/src/app/(dashboard)/timeline/page.tsx:22-75`, `ui/src/app/(dashboard)/upcoming/page.tsx:39-80`
- **Problem:** Typing partial namespace strings triggers uncancelled requests per keystroke and can race a stale `403 Forbidden` over valid results for namespace-scoped users.
- **Fix:** Debounce filter inputs (or use a `<select>` of visible namespaces) and cancel/ignore superseded requests via `AbortController` or request sequence ID.

#### M11. Local Dev `--mode=all` Friction (Webhook Certs & Missing In-Process Log Bridge)
- **Files:** `hack/dev-ui/compose.yaml:8-15`, `cmd/controller/app/app.go:221-249, 289-302`
- **Problem:** `--mode=all` requires webhook TLS certs at `/tmp/k8s-webhook-server/serving-certs` to start, and when `--valkey-addr` is empty, controller `NoopPublisher` is not wired to API `MemoryStreamBus` (so live logs don't stream in single-process dev).
- **Fix:** Either add `--enable-webhook` / document `--mode=api` in `compose.yaml`, and in `ModeAll` without Valkey bridge streaming events into `MemoryStreamBus`.

---

### Low

- **L1. Client Form Validation vs CRD/Webhook:** Disable/omit `leadTime` when `exceptionType !== "suspend"` (`exception-form.tsx:260, 595-604`); enforce `retries <= 10` (`plan-form.tsx:254-262`); validate `HH:MM` and `start !== end`.
- **L2. `ListExceptions` `?state=Pending`:** Match `status.state == ""` as `Pending` (`internal/api/server/exceptions.go:64-66`, consistent with `status_board.go:347-352`).
- **L3. Scheduler Upcoming Event Edge Cases:** `ComputeUpcomingEvents` (`internal/scheduler/upcoming.go:119-156`) can skip a future exception whose `ValidFrom` falls between `cursor` and the next base transition; `deriveEventCause` (`internal/api/server/upcoming.go:139-163`) checks `[ValidFrom, ValidUntil)` rather than exception windows.
- **L4. Helm / Docker / Makefile Tightening:**
  - Remove unused read-only `pods`/`jobs` rules from `charts/hibernator/templates/apiserver-rbac.yaml:41-48`.
  - Add `automountServiceAccountToken: false` to `charts/hibernator/templates/ui-deployment.yaml`.
  - Use `adduser --system --uid 1001 -G nodejs nextjs` in `ui/Dockerfile:23`.
  - Pin `oapi-codegen@v2.9.0` in `Makefile:398` (instead of `@latest`).
  - Document in `values.yaml` that `valkey.addr` is required for `apiServer.replicaCount > 1` and live log streaming, and note `postgres` in `hack/dev-ui/compose.yaml` is reserved for P2.
- **L5. Hardening & Minor UX Polish:**
  - Reject `role:`-prefixed JWT claims in `internal/api/auth/casbin.go:406-422`.
  - Expose CLI flag / env var for `RevocationFailClosed` (`cmd/controller/app/app.go:373`).
  - Make `/api/v1/me` scope calculation deny-aware (`internal/api/server/server.go:229-238`).
  - Pass `?returnTo=` on Sign In links (`ui/src/app/(dashboard)/layout.tsx:53-60`).
  - Provide Sign In / `router.refresh()` action on `401` errors (`ui/src/app/(dashboard)/page.tsx:303-311`).
  - Distinguish `EventSource.CLOSED` error copy in `LiveLogViewer` (`ui/src/components/live-log-viewer.tsx:156-162`).
  - Fix connector `<select>` namespace matching in `PlanForm` (`ui/src/components/plan-form.tsx:1194-1203`).
  - Harden `204`/`205`/`304` null body and `request.signal.aborted` handling in `ui/src/lib/proxy/upstream.ts:109, 133`.

---

## Verified Clean

- OpenAPI <-> TypeScript contract (`ui/src/lib/api/schema.d.ts` has zero diff against `api/openapi/v1/openapi.yaml`).
- CRUD JSON payload shapes match Go `DisallowUnknownFields` structs.
- D8 BFF boundary: zero RBAC/authorization logic in `ui/`.
- D10 ownership classification precedence (`gitops` > `hibernator` > `naked`) and UI read-only gating on detail/edit pages while keeping `Create ScheduleException` enabled.
- D11 `app.kubernetes.io/part-of: hibernator` labels across Go builders, CLI, Helm, and kustomize, with `ProbeJobSelector` kept backward-compatible.
- F5 restore ConfigMap naming (`hibernator-restore-<planName>`) and `<target>.json` schema alignment.
- JWT algorithm pinning (`HS256`/`RS256`/`EdDSA`/`ES256|384|512`), logout revocation flow, and unbuffered SSE BFF proxying.
- `apiserver-rbac.yaml` has zero `secrets` permissions and zero `jobs` write permissions.
