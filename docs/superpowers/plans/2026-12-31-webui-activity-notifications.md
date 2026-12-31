# Implementation Plan: Web UI Activity Feed & Notifications

**Date**: 2026-12-31
**Design Spec**: `docs/superpowers/specs/2026-12-30-webui-activity-notifications-design.md`

---

## Execution Strategy

1. **Stage 1 — OpenAPI Contract & Codegen (Sequential foundation)**
   - Add `GET /api/v1/activity`, `ActivityResponse`, `ActivityEvent`, `ActivityCategory`, `ActivitySeverity`, `ActivityEventKind`, and extend `FleetStreamEventType` (`activity`) + `FleetStreamEvent.activity` in `api/openapi/v1/openapi.yaml`.
   - Regenerate Go stubs (`make generate-openapi` → `internal/api/v1/gen.go`) and TypeScript types (`cd ui && npm run generate:api` → `ui/src/lib/api/schema.d.ts`).
2. **Stage 2 — Parallel Implementation (3 non-overlapping workstreams)**
   - **Workstream A (Backend — Go):**
     - `internal/api/auth/route.go`: register `GET /activity` with `collection(ResourceStatusBoard, ActionGet)`.
     - `internal/api/server/activity_store.go`: `ActivityStore` interface, `MemoryActivityStore` ring buffer, `ValkeyActivityStore` shared list + atomic `SET NX` dedupe + seed lock.
     - `internal/api/server/activity_diff.go`: semantic diff functions (`diffPlan`, `diffException`, `diffConnector`), deterministic `dedupeKey` builders, cold-start seeder (`seedActivityStore`).
     - `internal/api/server/activity.go`: `ListActivity` handler with per-item Casbin filtering (`fleetEventResource`) + query filters (`namespace`, `category`, `severity`, `since`, `limit`), and `recordActivity` helper.
     - Wire into `server.go`, `watch.go`, `stream.go` (`isRepeatedChange` for `activity`), `plans.go`, `plan_actions.go`, `exceptions.go`, `connectors.go`, and `cmd/controller/app/app.go`.
     - Unit tests: `activity_store_test.go`, `activity_diff_test.go`, `activity_test.go`, plus `authz_audit_test.go` / `watch_test.go` / `stream_test.go` coverage.
   - **Workstream B (Frontend — Next.js/TypeScript):**
     - `ui/src/lib/api/types.ts` & `ui/src/lib/api/client.ts`: `getActivity` client method and exported activity types.
     - `ui/src/lib/views/activity.ts`: per-user `localStorage` watermark store (`hibernator.activity.watermark.v1:<subject>`), unread helpers, resource href builder, filter helpers.
     - `ui/src/components/fleet-events-context.tsx`: handle `"activity"` SSE frames via subscriber callback without bumping `revision` or overwriting `lastEvent`.
     - `ui/src/components/activity-context.tsx`: `ActivityProvider` (initial fetch, first-visit watermark init, live SSE subscription, reconnect `?since=` catch-up, toast queue, cross-tab `storage` sync).
     - `ui/src/components/activity-bell.tsx`: topbar Notification Bell + severity-aware unread badge + accessible Popover / mobile drawer feed.
     - `ui/src/components/activity-toasts.tsx`: bottom-right high-severity live toast stack (max 3, `warning` 10s hover-paused, `error` explicit dismiss).
     - `ui/src/components/dashboard-shell.tsx`: mount `ActivityProvider`, `ActivityBell`, and `ActivityToasts`.
     - `ui/src/app/(dashboard)/exceptions/page.tsx`: initialize `namespace` and `search` filters from URL query params on mount so exception activity links land directly on the matching exception.
     - `ui/src/app/globals.css`: styles using existing Hibernator Console tokens (light + dark themes, reduced-motion support).
     - Unit/component tests in `ui/src/lib/views/__tests__/` and `ui/src/components/__tests__/`.
   - **Workstream C (Documentation):**
     - `website/docs/user-guides/web-ui.md`: document Activity Bell, unread badge semantics, high-severity toasts, and Valkey-shared retention.
     - `website/docs/reference/rest-api.md`: document `GET /api/v1/activity` and the `activity` SSE event frame.
3. **Stage 3 — Final Verification**
   - `go test -race ./internal/api/... ./cmd/controller/app/...`
   - `cd ui && npm test && npm run lint && npm run build`
   - Check `git status` & `git diff --stat`; leave changes unstaged/staged without auto-committing.
