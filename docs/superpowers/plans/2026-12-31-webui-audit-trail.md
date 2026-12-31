# Implementation Plan: Web UI Audit Trail

**Date**: 2026-12-31
**Design Spec**: `docs/superpowers/specs/2026-12-31-webui-audit-trail-design.md`

---

## Execution Strategy

1. **Stage 1 — OpenAPI Contract & Codegen (Sequential foundation)**
   - Add `GET /api/v1/audit`, `GET /api/v1/audit/export`, `AuditSource`, `AuditOutcome`, `AuditResourceKind`, `AuditEntry`, `AuditStoreMeta`, `AuditFacets`, and `AuditListResponse` to `api/openapi/v1/openapi.yaml`.
   - Regenerate `internal/api/v1/gen.go` (`make generate-openapi`) and `ui/src/lib/api/schema.d.ts` (`npm --prefix ui run generate:api`).
2. **Stage 2 — Parallel Implementation (3 strictly disjoint workstreams)**
   - **Workstream A — Backend (`internal/audit/`, `internal/validationwebhook/`, `internal/api/`, `cmd/controller/app/`):**
     - `internal/audit`: `Entry`, `Store`, `MemoryStore` (1,000), `ValkeyStore` (10,000 / 30d at `hibernator:audit:entries`), `AsyncRecorder` (256-entry non-blocking worker with graceful drain), plus unit tests.
     - `internal/validationwebhook`: support `CREATE`/`UPDATE`/`DELETE` across all 5 CRDs (add pass-through `K8SCluster` validator), skip `DryRun` and `controllerSAUsername`, record allowed & denied admission requests with `req.UserInfo.Username` & `Groups` + concise diff summary via `AsyncRecorder`, plus unit tests.
     - `internal/api/auth`: add `ResourceAudit = "audit"`, `global(ResourceAudit, ActionGet)` (`*/*`), register `GET /audit` and `GET /audit/export`, add `OnAuthzDenied` hook in `MiddlewareConfig`.
     - `internal/api/server`: update `GetMe` to advertise `audit:get` (`*/*`) only when allowed; implement `ListAuditEntries` and `ExportAuditEntries` (JSON + formula-injection-safe CSV); record API writes (`allowed`/`failed`) and `403` denials across all write handlers (`plans.go`, `plan_actions.go`, `exceptions.go`, `connectors.go`, `restore_changes.go`), plus unit tests.
     - `cmd/controller/app`: initialize `audit.Store` (Valkey or memory fallback), resolve `controllerSAUsername` (Downward API `CONTROLLER_SERVICE_ACCOUNT` + `CONTROL_PLANE_NAMESPACE` → SA token `sub` fallback → CLI override), inject `AsyncRecorder` into webhook and `audit.Store` + `OnAuthzDenied` into API server, drain on shutdown.
   - **Workstream B — Frontend (`ui/`):**
     - `ui/src/lib/api/types.ts`, `ui/src/lib/api/client.ts`: audit types & `getAudit`.
     - `ui/src/lib/views/audit.ts`: `canReadAudit`, resource hrefs, export URL builder, time-range & badge helpers.
     - `ui/src/components/dashboard-shell.tsx`: conditionally render `Audit Trail` nav link only when `canReadAudit(me)` is true.
     - `ui/src/app/(dashboard)/audit/page.tsx`: full Audit Trail console with permission guard, storage/webhook badges, CSV/JSON export, filter bar, expandable detail rows, pagination, and honest loading/empty/error states.
     - `ui/src/app/globals.css`: light & dark theme styles for `/audit`.
     - Unit/component tests for `audit.ts`, `DashboardShell` RBAC gating, and `client.ts`.
   - **Workstream C — Helm Chart & Website Docs (`charts/hibernator/`, `hack/CHART_README.md.gotmpl`, `website/docs/`):**
     - `charts/hibernator/templates/webhook.yaml`: add `DELETE`, `k8sclusters`, `sideEffects: NoneOnDryRun`.
     - `charts/hibernator/templates/deployment.yaml`: add `CONTROLLER_SERVICE_ACCOUNT` downward API env.
     - `charts/hibernator/templates/valkey-deployment.yaml`: add `~hibernator:audit:*` to `hibernator` ACL user.
     - `charts/hibernator/values.yaml`: add built-in `role:auditor` (`p, role:auditor, audit, get, */*, allow`) while leaving `role:readonly` without `audit`.
     - `hack/CHART_README.md.gotmpl` → regenerate `charts/hibernator/README.md` via `helm-docs`.
     - `website/docs/user-guides/web-ui.md` & `website/docs/reference/rest-api.md`.
3. **Stage 3 — Final Cross-Stack Verification**
   - `go test -race -count=1 ./internal/audit/... ./internal/validationwebhook/... ./internal/api/... ./cmd/controller/app/...` + `go vet` + `go build -o bin/controller ./cmd/controller`
   - `npm --prefix ui run typecheck && npm --prefix ui run lint && npm --prefix ui test && npm --prefix ui run build`
   - `helm lint charts/hibernator` + all `charts/hibernator/ci/*.yaml` renders.
