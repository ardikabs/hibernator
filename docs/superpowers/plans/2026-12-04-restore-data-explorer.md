# Restore Data Explorer Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Web UI page at `/plans/<ns>/<name>/restore` to explore a plan's restore data and make the few fixes the CLI offers (exclude/include, edit state, remove, export/import), with the same effect as `kubectl hibernator restore`.

**Architecture:** Restore-entry edits move into shared helpers in `internal/restore` that the CLI and a new API endpoint both call. The API adds one change endpoint and one export endpoint behind a new `restore update` Casbin action, guarded by the ConfigMap `resourceVersion` and the plan phase. The UI adds pure view logic in `ui/src/lib/views`, a two-pane page, and modal dialogs reusing `ConfirmDeleteDialog`.

**Tech Stack:** Go (controller-runtime, oapi-codegen, Casbin), Next.js/React/TypeScript (openapi-typescript, vitest).

**Spec:** `docs/superpowers/specs/2026-12-04-restore-data-explorer-design.md`

## Global Constraints

- **Never commit.** The user commits; every "Commit" step is replaced by "leave uncommitted".
- OpenAPI-first: edit `api/openapi/v1/openapi.yaml`, then `make generate-openapi` (Go) and `cd ui && npm run generate:api` (TS). Never hand-edit `internal/api/v1/gen.go` or `ui/src/lib/api/schema.d.ts`.
- Console exports must be byte-identical to `kubectl hibernator restore export` (the raw `<target>.json` value); console imports must accept CLI exports and vice versa.
- A file for another target is refused ("cross-target import").
- Writes refused with `409 plan_busy` while the plan phase is `Hibernating` or `WakingUp`; with `409 restore_changed` when the sent `resourceVersion` is not current.
- GitOps-managed plans are not blocked (the restore ConfigMap isn't in Git).
- Annotations stamped on every console write: `hibernator.ardikabs.com/restore-modified-by` (principal subject) and `hibernator.ardikabs.com/restore-modified-at` (RFC3339 UTC).
- Casbin: resource `restore`, new action `update`. Read-only roles keep `restore get` only.
- Copy: sentence case, plain words, no transport jargon. Warning banner text is fixed (Task 6).
- Spec deviation (routing): export is `GET /api/v1/plans/{ns}/{name}/restore/export?target=<t>` instead of a `/targets/{t}/export` path, so every restore route stays within the auth middleware's 5-segment plan routes.
- Temp files go in the session scratchpad; binaries in `bin/`.

## Review Focus

1. **Resource IDs with `/`, spaces or unicode** (e.g. `default/Deployment/api`): must round-trip through URL query (`?resource=`), the change body and the UI selection. → Task 3 test `TestChangeRestoreExcludeResourceIDWithSlash`; Task 5 test "parses an encoded resource from the URL".
2. **Restore data that changed under an open dialog** (another person, or the controller after a wakeup): expect a 409 shown inside the dialog with "Reload to see the latest", nothing written. → Task 3 `TestChangeRestoreStaleResourceVersionIsConflict`; Task 7 dialog test via `describeRestoreChangeError`.
3. **An entry that isn't valid JSON** (hand-edited ConfigMap): page still loads, that target shows "can't be read", and every change to it is refused with 400, other targets still editable. → Task 3 `TestChangeRestoreUnreadableEntryIsRejected`.
4. **Import of a file that isn't a restore entry** (a single-resource export, random JSON, empty file): refused with a clear message, nothing written. → Task 1 `TestParseBackupRejectsNonEntry`; Task 7 `parseImportFile` test.
5. **Editing state to a non-object** (`[]`, `"x"`, `null`) or invalid JSON: the Save button stays disabled with the parse error shown; the API also rejects it. → Task 4 `parseStateDraft` test; Task 3 `TestChangeRestoreEditStateRequiresObject`.

---

### Task 1: Shared restore-entry edit helpers, used by the CLI

**Files:**
- Create: `internal/restore/edit.go`, `internal/restore/edit_test.go`
- Modify: `cmd/kubectl-hibernator/cli/restore/drop.go`, `prune.go`, `import.go`, `export.go` (`loadTargetEntry` → `restore.LoadEntry`)
- Modify: `internal/wellknown/annotations.go` (two annotation constants)

**Interfaces:**
- Produces (package `restore`):
  - `var ErrTargetNotFound, ErrResourceNotFound, ErrCrossTarget, ErrNotAnEntry error`
  - `func EntryKey(target string) string` → `target + ".json"`
  - `func LoadEntry(cm *corev1.ConfigMap, target string) (Data, error)` — `ErrTargetNotFound` when the key is absent; JSON errors wrapped.
  - `func StoreEntry(cm *corev1.ConfigMap, target string, d Data) error`
  - `func (d *Data) SetExcluded(ids []string, excluded bool) error` — all-or-nothing: any unknown id returns `ErrResourceNotFound` (wrapped with the id) and changes nothing.
  - `func (d *Data) KeepOnly(ids []string) error` — includes `ids`, excludes all others; unknown id → `ErrResourceNotFound`, nothing changed.
  - `func (d *Data) ReplaceState(id string, state map[string]any) error` — `ErrResourceNotFound` if absent.
  - `func (d *Data) Drop(id string) error` — removes from `State` and `Status`.
  - `func ParseBackup(raw []byte, target string) (Data, error)` — `ErrNotAnEntry` when `target` field is empty or JSON isn't an object; `ErrCrossTarget` when it names another target.
  - `func DiffResourceIDs(current, incoming Data) (added, removed, changed []string)` — moved verbatim from `import.go`.
  - `func StampModified(cm *corev1.ConfigMap, by string, at time.Time)`
- Produces (package `wellknown`): `AnnotationRestoreModifiedBy = "hibernator.ardikabs.com/restore-modified-by"`, `AnnotationRestoreModifiedAt = "hibernator.ardikabs.com/restore-modified-at"`.

- [ ] **Step 1: Write the failing tests** in `internal/restore/edit_test.go`:
  - `TestSetExcludedIsAllOrNothing`: entry with `a`, `b`; `SetExcluded([]string{"a","zz"}, true)` → `errors.Is(err, ErrResourceNotFound)`, `a` not excluded. `SetExcluded([]string{"a"}, true)` → `Status["a"].Excluded == true`; then `false` → false.
  - `TestKeepOnly`: entry `a`,`b`,`c`, `c` excluded; `KeepOnly([]string{"a","c"})` → `a`,`c` included, `b` excluded; unknown id → error, unchanged.
  - `TestReplaceStateAndDrop`: replace `a` → new map stored; `Drop("a")` removes `State["a"]` and `Status["a"]`; `Drop("missing")` → `ErrResourceNotFound`.
  - `TestParseBackupRejectsNonEntry`: `[]byte("[]")`, `[]byte("{}")`, `[]byte(`{"replicas":3}`)`, `[]byte("")` → `ErrNotAnEntry`; `{"target":"other",...}` for target `t` → `ErrCrossTarget`; a valid entry → equal `Data`.
  - `TestLoadStoreEntryRoundTrip`: `StoreEntry` then `LoadEntry` equal; missing target → `ErrTargetNotFound`.
  - `TestStampModified`: annotations set, `at` in UTC RFC3339.
- [ ] **Step 2: Run** `go test ./internal/restore/ -run 'SetExcluded|KeepOnly|ReplaceState|ParseBackup|LoadStore|StampModified'` — Expected: FAIL (undefined).
- [ ] **Step 3: Implement** `internal/restore/edit.go` and the two wellknown constants.
- [ ] **Step 4: Run** the same command — Expected: PASS.
- [ ] **Step 5: Refactor the CLI** `drop`, `prune` (non-`--delete` path uses `KeepOnly`; `--delete` uses `Drop`), `import` (target path uses `ParseBackup` + `DiffResourceIDs`; resource path keeps its own logic), `export`/`loadTargetEntry` delegating to `LoadEntry`. CLI output text unchanged.
- [ ] **Step 6: Run** `go test ./cmd/kubectl-hibernator/... ./internal/restore/...` — Expected: PASS, including `weekend_workflow_test.go`.
- [ ] **Step 7:** leave uncommitted.

### Task 2: API contract, routing and permissions

**Files:**
- Modify: `api/openapi/v1/openapi.yaml`; regenerate `internal/api/v1/gen.go`, `ui/src/lib/api/schema.d.ts`
- Modify: `internal/api/auth/middleware.go` (5-segment plan routes), `internal/api/auth/middleware_test.go`
- Modify: `charts/hibernator/values.yaml` (commented example line `# p, role:dev-team, restore, update, dev-*/*, allow` next to the existing `restore get` example), `hack/dev-ui/demo/rbac.yaml` (`p, role:team-a, restore, update, team-a/*, allow` so the demo's team-a user can edit)

**Interfaces:**
- Produces (OpenAPI → generated Go/TS):
  - `PlanRestoreResponse` gains optional `resourceVersion: string`, `modifiedBy: string`, `modifiedAt: date-time`.
  - `RestoreChangeRequest`: `op` (enum `exclude`, `include`, `keepOnly`, `editState`, `remove`, `import`, required), `target` (string, required), `resourceVersion` (string, required), `resourceIds` (string[], for `exclude`/`include`/`keepOnly`/`editState`/`remove`; `keepOnly` includes these and excludes every other resource of the target, like `restore prune`), `state` (object, for `editState`), `entry` (object, for `import`).
  - `POST /api/v1/plans/{namespace}/{name}/restore/changes`, operationId `ChangePlanRestore` → 200 `PlanRestoreResponse` (fresh read after the write); 400 `validation_failed`; 403; 404 `not_found`; 409 `restore_changed` | `plan_busy`.
  - `GET /api/v1/plans/{namespace}/{name}/restore/export?target=`, operationId `ExportPlanRestoreTarget` → 200 `application/json` free-form object; 404.
  - Server interface methods (generated): `ChangePlanRestore(w, r, namespace, name string)`, `ExportPlanRestoreTarget(w, r, namespace, name string, params v1.ExportPlanRestoreTargetParams)`.
- Produces (auth): 5-segment `plans/{ns}/{name}/restore/changes` + POST → `{resource: restore, action: update, object: ns/name}`; `plans/{ns}/{name}/restore/export` + GET → `{restore, get}`; other methods on those paths → deny. `actions/{action}` unchanged.

- [ ] **Step 1: Write the failing test rows** in `middleware_test.go`'s route table:
  - `{"POST", "/api/v1/plans/team-a/app/restore/changes", scoped restore update "team-a/app"}`
  - `{"GET", "/api/v1/plans/team-a/app/restore/changes", deny}`
  - `{"GET", "/api/v1/plans/team-a/app/restore/export", scoped restore get "team-a/app"}`
  - `{"POST", "/api/v1/plans/team-a/app/restore/export", deny}`
  - existing `actions/suspend` row still passes.
- [ ] **Step 2: Run** `go test ./internal/api/auth/ -run Classify` — Expected: FAIL on the new rows.
- [ ] **Step 3: Implement** the routing (a `classifyPlanRestoreRoute(method, ns, name, seg string)` called from `case 5` when `parts[3] == "restore"`), edit the OpenAPI spec, run both generators. Add stub handlers returning 501 in `internal/api/server/restore_changes.go` so the build passes.
- [ ] **Step 4: Run** `go build ./... && go test ./internal/api/auth/ && (cd ui && npx tsc --noEmit)` — Expected: PASS.
- [ ] **Step 5:** leave uncommitted.

### Task 3: API handlers for changes and export

**Files:**
- Create: `internal/api/server/restore_changes.go` (replace the stubs), `internal/api/server/restore_changes_test.go`
- Modify: `internal/api/server/restore.go` (`GetPlanRestore` fills `resourceVersion`, `modifiedBy`, `modifiedAt` from the ConfigMap)

**Interfaces:**
- Consumes: Task 1 helpers and constants; Task 2 generated types.
- Produces: the endpoints' behaviour below; `func applyRestoreChange(d *restore.Data, req v1.RestoreChangeRequest) error` (pure, returns `restore.Err*` or a validation error) for unit testing.

Behaviour (in order): principal from context → read plan via `s.apiReader` (404) → phase `Hibernating`/`WakingUp` → 409 `plan_busy` "Wait until the plan finishes hibernating or waking up." → read ConfigMap via `s.apiReader` (404 "This plan has no restore data yet.") → `req.ResourceVersion != cm.ResourceVersion` → 409 `restore_changed` "This restore data changed since you opened it. Reload to see the latest, then try again." → `LoadEntry` (404 for unknown target; 400 `validation_failed` "The saved data for <target> can't be read, so it can't be changed here." for invalid JSON) → `applyRestoreChange` (`ErrResourceNotFound`/`ErrCrossTarget`/`ErrNotAnEntry`/missing fields → 400) → `StoreEntry` → `StampModified(cm, principal.Subject, s.clock.Now())` → `s.client.Update` (an API conflict → 409 `restore_changed`; other Kube errors through `writeKubeRejection`) → respond with the same body as `GetPlanRestore`.
`import` replaces the whole entry with `ParseBackup` of the JSON-encoded `entry`. Export: `LoadEntry` existence check, then write the raw `cm.Data[EntryKey(target)]` string with `Content-Type: application/json`.

- [ ] **Step 1: Write the failing tests** (use `newTestEnv` and `restoreEntry` from `restore_test.go`; admin token):
  - `TestChangeRestoreExcludeAndInclude`: exclude `["default/Deployment/api"]` → 200, response resource `excluded: true`, ConfigMap annotations `restore-modified-by == "github:root"`; include → false.
  - `TestChangeRestoreExcludeResourceIDWithSlash`: the id above round-trips (covered by the previous test's id; assert the stored key is unchanged).
  - `TestChangeRestoreKeepOnlyIsOneWrite`: `keepOnly ["a"]` on `a`,`b` → one Update call (count via interceptor), `b` excluded, `a` included.
  - `TestChangeRestoreEditStateRequiresObject`: `state` missing → 400; valid object → stored state equals it.
  - `TestChangeRestoreRemove`: resource gone from `state` and `status`; unknown id → 400.
  - `TestChangeRestoreImportRefusesOtherTarget`: entry with `target: "other"` → 400 message contains "another target"; matching entry → replaced.
  - `TestChangeRestoreStaleResourceVersionIsConflict`: wrong `resourceVersion` → 409 `restore_changed`, ConfigMap unchanged.
  - `TestChangeRestoreBusyPlanIsConflict`: plan phase `Hibernating` → 409 `plan_busy`.
  - `TestChangeRestoreUnreadableEntryIsRejected`: entry `"not json"` → 400; another target in the same ConfigMap still accepts a change.
  - `TestChangeRestoreRequiresUpdatePermission`: a token with only `restore get` → 403.
  - `TestExportPlanRestoreTargetIsRawEntry`: body bytes equal the ConfigMap value; unknown target → 404.
  - `TestGetPlanRestoreCarriesResourceVersionAndModifier`.
- [ ] **Step 2: Run** `go test ./internal/api/server/ -run 'ChangeRestore|ExportPlanRestore|GetPlanRestoreCarries'` — Expected: FAIL.
- [ ] **Step 3: Implement** the handlers.
- [ ] **Step 4: Run** `go test ./internal/api/... && go vet ./internal/api/...` — Expected: PASS.
- [ ] **Step 5:** leave uncommitted.

### Task 4: UI view logic (pure)

**Files:**
- Create: `ui/src/lib/views/restore-explorer.ts`, `ui/src/lib/views/json-diff.ts`, tests in `ui/src/lib/views/__tests__/restore-explorer.test.ts`, `json-diff.test.ts`

**Interfaces:**
- Consumes: generated `PlanRestoreResponse`, `RestoreTarget`, `RestoreResource`, `RestoreChangeRequest`, `PlanPhase`.
- Produces:
  - `type ResourceFilter = "all" | "excluded" | "stale" | "notLive"`
  - `function filterRestoreTree(targets: RestoreTarget[], filter: ResourceFilter, query: string): RestoreTarget[]` — targets keep only matching resources; a target with zero matches is dropped unless `filter === "all" && query === ""`. Query is case-insensitive substring on resource id.
  - `function readExplorerSelection(params: URLSearchParams): { target?: string; resource?: string }` and `function explorerSelectionHref(base: string, sel: { target?: string; resource?: string }): string`
  - `function restoreChangeAvailability(phase: PlanPhase | undefined, canUpdate: boolean): { allowed: boolean; reason?: string; note?: string }` — not allowed when `!canUpdate` (no reason; buttons hidden) or phase `Hibernating`/`WakingUp` (reason "Wait until the plan finishes hibernating or waking up."); `note` when phase `Active`: "The plan is awake; this data is replaced at its next hibernation, so this change only matters if that doesn't happen first."
  - `function canUpdateRestore(me: CurrentUserResponse | null): boolean` — true when the `restore` rule lists `update` or `*`.
  - `function parseStateDraft(text: string): { ok: true; state: Record<string, unknown> } | { ok: false; error: string }` — errors: "Enter valid JSON: <parser message>" / "The saved state must be a JSON object, like { \"replicas\": 3 }."
  - `function parseImportFile(text: string, target: string): { ok: true; entry: Record<string, unknown> } | { ok: false; error: string }` — mirrors `ParseBackup`: "This file isn't a restore data export." / "This file is for target <x>, not <target>."
  - `function diffEntryResources(current: RestoreTarget, incoming: Record<string, unknown>): { added: string[]; removed: string[]; changed: string[] }`
  - `function describeRestoreChangeResult(op: RestoreChangeRequest["op"], target: string, ids: string[]): string` — e.g. "Excluded default/Deployment/api from the next wakeup.", "Included 2 resources in the next wakeup.", "Saved the new state of db-prod-01.", "Removed db-prod-01 from the restore data.", "Imported the restore data for api-workloads.", keepOnly → "Updated which resources the next wakeup brings back for api-workloads."
  - `function describeRestoreChangeError(err: ParsedApiError): string` — 409 `restore_changed` → server message; `plan_busy` → server message; 403 → "You don't have permission to change restore data for this plan."; otherwise the message.
  - (json-diff.ts) `function diffJsonLines(before: unknown, after: unknown): { kind: "same" | "added" | "removed"; text: string }[]` — line LCS over `JSON.stringify(x, null, 2)` (sorted keys).

- [ ] **Step 1: Write the failing tests** covering every function above, including: "parses an encoded resource from the URL" (`?target=t&resource=default%2FDeployment%2Fapi` → `resource: "default/Deployment/api"`, and `explorerSelectionHref` round-trips it); `parseStateDraft("[]")`, `("null")`, `("\"x\"")`, `("{")` errors; `parseImportFile("")`, a single-resource export `{"replicas":3}`, a cross-target file; `diffJsonLines` with sorted-key reorder producing no changes.
- [ ] **Step 2: Run** `cd ui && npx vitest run src/lib/views/__tests__/restore-explorer.test.ts src/lib/views/__tests__/json-diff.test.ts` — Expected: FAIL.
- [ ] **Step 3: Implement** both files.
- [ ] **Step 4: Run** the same — Expected: PASS.
- [ ] **Step 5:** leave uncommitted.

### Task 5: Explorer page (read-only) and the entry link

**Files:**
- Create: `ui/src/app/(dashboard)/plans/[namespace]/[name]/restore/page.tsx`, `ui/src/components/restore-explorer/restore-tree.tsx`, `resource-detail.tsx`, `target-detail.tsx`
- Modify: `ui/src/components/restore-data-panel.tsx` (header link **Open explorer** to `/plans/<ns>/<name>/restore`; resource IDs link to `explorerSelectionHref`), `ui/src/app/globals.css` (`.restore-explorer*`: two columns ≥ 960px, stacked below)

**Interfaces:**
- Consumes: Task 4 functions; `GET /restore` and `GET /plans/{ns}/{name}` (for phase and next wakeup via `controls.nextWakeUp`); `TimezoneTimestamp`; `useCurrentUser`.
- Produces: `RestoreExplorerPage` loading data; `RestoreTree({ targets, selection, onSelect, filter, query })`; `ResourceDetail({ target, resource, actions?: ReactNode })`; `TargetDetail({ target, actions?: ReactNode })` — `actions` slots are filled by Task 6.

Page content per spec "What the user sees": breadcrumb `Status Board / <ns> / <name> / Restore Data`; subtitle "Saved at hibernation, read at wakeup. Plan is <phase>; next wakeup <time>."; left tree with search, filter select (All / Excluded / Stale / Not live), executor, counts, ⊘ for excluded, "Missed N captures" for `staleCount > 0`, ✓ Restored; right pane per selection; "Not in the plan" group for `inPlan === false`; empty states ("No restore data yet; it's saved at the next hibernation." for no ConfigMap; "No resources match." for filters); legend for the four badges with the spec's wording; "Last changed in the console by <modifiedBy>, <modifiedAt>" when set. Selection syncs to the URL with `router.replace`. Saved state shown with `formatStateJson` and a **Copy JSON** button.

- [ ] **Step 1: Write the failing test** `ui/src/components/__tests__/restore-explorer.test.tsx` with `renderToStaticMarkup`: `RestoreTree` renders target names, the excluded marker and "Missed 2 captures"; `ResourceDetail` renders the formatted state and the "Excluded" badge text.
- [ ] **Step 2: Run** `cd ui && npx vitest run src/components/__tests__/restore-explorer.test.tsx` — Expected: FAIL.
- [ ] **Step 3: Implement** the components, page and panel link.
- [ ] **Step 4: Run** `cd ui && npm run typecheck && npm run lint && npx vitest run` — Expected: PASS.
- [ ] **Step 5:** leave uncommitted.

### Task 6: Change dialogs and the warning banner

**Files:**
- Create: `ui/src/components/restore-explorer/restore-change-dialog.tsx` (shared modal shell: title, action-specific warning line, optional "Export a backup first" button, body slot, error banner, Cancel / confirm), `exclusion-dialog.tsx` (single resource: `exclude`/`include`; "Choose resources for next wakeup" checklist: one `keepOnly` request with the checked ids, summary "N excluded, M included" from the difference with the current markers), `edit-state-dialog.tsx` (textarea + `diffJsonLines` view, Save disabled until `parseStateDraft` ok and the diff is non-empty), `import-dialog.tsx` (file input → `parseImportFile` → `diffEntryResources` summary → type target name)
- Modify: `resource-detail.tsx`/`target-detail.tsx` callers in the page to pass `actions`; **Remove from restore data** uses `ConfirmDeleteDialog` with `noun="resource"`, `name=<resource id>`, consequences `["The next wakeup won't restore it, and it's captured again at the next hibernation."]`
- Modify: page to render the banner when `canUpdateRestore(me)`

**Interfaces:**
- Consumes: Task 4 (`restoreChangeAvailability`, `parseStateDraft`, `parseImportFile`, `diffEntryResources`, `describeRestoreChangeResult`, `describeRestoreChangeError`, `diffJsonLines`); `POST /restore/changes` with the page's `resourceVersion`; `GET /restore/export` for both **Export** and the in-dialog backup button (download as `<plan>-<target>.json` via `downloadYamlFile`'s blob approach or a new `downloadJsonFile` in `ui/src/lib/yaml/export.ts`).
- Produces: after success, the page sets a success banner with `describeRestoreChangeResult(...)` and reloads the restore data.

Banner (exact copy, `banner banner--warning`):
> **Changing restore data is rarely needed.** The next wakeup uses exactly what is saved here. A wrong change can leave resources down, bring them back with old settings, or put the plan into Error and hold its schedule until someone fixes it. Before you change anything, be sure why the saved data is wrong: for example it went stale, someone else is changing it, or an earlier error left it incomplete. Left alone, hibernation and wakeup handle this data safely on their own.

Per-dialog warning lines: exclude — "The next wakeup leaves this resource down until someone brings it back."; include — "The next wakeup brings this resource back using the state saved here."; edit state — "The next wakeup restores this resource with exactly this state."; import — "This replaces everything saved for <target>." Each dialog also shows `availability.note` when present. Disabled buttons carry `availability.reason` as `title`.

- [ ] **Step 1: Write the failing tests** (static render): the banner text appears only with `canUpdate`; `EditStateDialog` with an invalid draft renders the parse error and a disabled Save; `ImportDialog` summary renders "1 added, 1 removed, 0 changed" from a prepared parse result.
- [ ] **Step 2: Run** the new test file — Expected: FAIL.
- [ ] **Step 3: Implement** the dialogs and wiring.
- [ ] **Step 4: Run** `cd ui && npm run typecheck && npm run lint && npx vitest run` — Expected: PASS.
- [ ] **Step 5:** leave uncommitted.

### Task 7: Docs and end-to-end check in the demo

**Files:**
- Modify: `website/docs/user-guides/web-ui.md` (new "Restore Data explorer" section: what it shows, the fixes, when changes are refused, permission `restore update`), `website/docs/reference/rest-api.md` (two endpoints, error codes, annotations), `website/docs/user-guides/cli.md` restore section (one-line cross-link)
- Modify: `hack/dev-ui/demo/seed.yaml` if needed so `team-a/nightly-shutdown` has an entry with an excluded and a stale resource

- [ ] **Step 1:** restart the demo (`make demo-ui` with the session's ports) and drive the page with the scratchpad CDP scripts: open the explorer from the panel link; select a resource (URL updates); exclude → success banner and `excluded` badge; include back; edit state with a diff and save; export downloads the raw entry; import that file back (summary shows 0 changes); open a second tab, change data, then submit from the first → "changed since you opened it"; sign in as `github:bob` → read-only, no banner. Expected: all behave as described, no console errors.
- [ ] **Step 2: Run** `go build ./... && go vet ./... && go test ./internal/... ./cmd/... ./pkg/...` and `cd ui && npm run typecheck && npm run lint && npx vitest run` — Expected: PASS.
- [ ] **Step 3:** leave uncommitted; report results.
