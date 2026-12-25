# Design Spec: Web UI Write Confirmations & Bulk ScheduleException Adoption

**Date**: 2026-12-25
**Status**: Proposed

---

## 1. Goals

1. **Confirmation dialog with a short review for all Web UI write actions**:
   - Every create, edit, and delete action in the Web UI presents a concise modal confirmation review before mutating cluster state.
2. **Adopt CLI bulk `ScheduleException` creation in the Web UI**:
   - Create `ScheduleException` resources targeting **one or multiple `HibernatePlan`s** in a single flow.
   - **Single-plan mode (0 or 1 target plan)**: Offer a **literal editable `Name`** field (required DNS-1123 name, preserving classic single-exception UX) plus a **`Generate`** button that populates an `exception-YYYYMMDD-xxxx` name on demand; submit the exact literal name without mutating on `409 already_exists`.
   - **Bulk mode (2 or more target plans)**: Auto-generate unique names per target plan using **`exception-YYYYMMDD-xxxx`** (4 lowercase alphanumeric chars), with a read-only preview list, a **`Regenerate Names`** button, and up to 3x `409 already_exists` suffix retry.
   - Capture **`reason`** (`hibernator.ardikabs.com/purpose`) and **`source/reference`** (`hibernator.ardikabs.com/reference`) annotations on create & edit, with placeholder/hint noting that source/reference can be an email subject or Slack thread link.
   - Display **`Reason`** and **`Source / Reference`** columns in the Exceptions overview table (with clickable links for `http(s)://` URLs and full search support in API & UI).

---

## 2. Backend & Contract Changes (Minimal, Clean, Backwards-Compatible)

### 2.1 New Well-Known Annotation
- In `internal/wellknown/annotations.go`:
  - Keep `AnnotationPurpose = "hibernator.ardikabs.com/purpose"` (used for `reason`, already set by CLI `--purpose`).
  - Add `AnnotationReference = "hibernator.ardikabs.com/reference"` — records the external source/reference for a `ScheduleException` (e.g., email subject, Slack thread link, ticket URL).
- In `internal/api/server/metadata.go`:
  - Allowlist `wellknown.AnnotationReference` alongside `wellknown.AnnotationPurpose` in `isReservedAnnotation` so it is **not** stripped by `createAnnotations` or `mergeMetadata` on `POST`/`PUT`.
- In `api/openapi/v1/openapi.yaml`:
  - Update `CreateObjectMetadata` and `UpdateObjectMetadata` documentation to note that `hibernator.ardikabs.com/purpose` and `hibernator.ardikabs.com/reference` are user-writable metadata annotations.
- In `internal/api/server/exceptions.go`:
  - Extend `matchesExceptionFilter` to match `searchNeedle` against `exc.Annotations[wellknown.AnnotationPurpose]` and `exc.Annotations[wellknown.AnnotationReference]`.

### 2.2 Bulk Creation API Strategy: Client-Orchestrated Fan-Out over Existing `POST /api/v1/exceptions`
- **Decision**: Orchestrate bulk creation from the Web UI by issuing `POST /api/v1/exceptions` per selected plan (retrying up to 3 times on `409 already_exists` with a fresh suffix, mirroring CLI `create.go:259-280`).
- **Rationale**:
  - Works seamlessly with existing Casbin per-namespace/per-object RBAC (`POST /api/v1/exceptions`) with zero new RBAC rules or OpenAPI route churn.
  - Preserves exact per-plan success/failure reporting (including partial success, per-plan 403/422 errors, and per-plan retry of failed items), matching CLI bulk semantics (`create.go:203-216`).
  - Lets the Confirmation Review Dialog display the **exact** generated `exception-YYYYMMDD-xxxx` names mapped to each target plan *before* submitting!

---

## 3. Web UI Feature 1: Confirmation Dialog for All Write Actions

### 3.1 Reusable `ConfirmWriteDialog` Component (`ui/src/components/confirm-write-dialog.tsx`)
- Follows the existing accessible `<dialog className="action-dialog">` pattern from `confirm-delete-dialog.tsx` and `plan-actions-menu.tsx`:
  - Native `<dialog>` opened via `showModal()` on mount; Escape/`onCancel` blocked while submitting.
  - Props:
    - `title: string` (e.g., `"Confirm HibernatePlan creation"`, `"Confirm ScheduleException updates"`, `"Confirm bulk creation (3 exceptions)"`)
    - `description?: string`
    - `items: Array<{ label: string; value: ReactNode }>` (structured `<dl>` short review)
    - `listSection?: { heading: string; items: Array<{ primary: string; secondary?: string }> }` (e.g., generated exception → target plan list, or plan targets list)
    - `warnings?: string[]` (rendered in `.banner.banner--warning`, e.g., dropping `executionOverride`, multi-timezone evaluation note, `suspend: true`)
    - `confirmLabel: string` (e.g., `"Create HibernatePlan"`, `"Save Changes"`, `"Create 3 Exceptions"`)
    - `submitting: boolean`
    - `error?: string` (rendered inline with `role="alert"`)
    - `onConfirm: () => void`
    - `onCancel: () => void`
- **Validation-first flow**: Submitting any form runs all client-side validation + async server-side executor param validation (`findBlockingParamErrors`) *first*. Only when valid does the form open `ConfirmWriteDialog`. Form `<button type="submit">` stays unchanged (preserving Enter-key submit and existing SSR tests).

### 3.2 Coverage of ALL Write Actions in the Web UI

| Write Action | Component / Page | Review Content |
|---|---|---|
| **Create / Edit `HibernatePlan`** | `ui/src/components/plan-form.tsx` | Action (Create/Update), `namespace/name`, timezone, off-hours windows summary, execution strategy & behavior (`mode`, `retries`, `suspend`), target count & target list (`name · type`), label count |
| **Create (single & bulk) / Edit `ScheduleException`** | `ui/src/components/exception-form.tsx` | Action (Create 1 / Bulk Create N / Update), generated name(s) → target `namespace/plan`, type (`awake`/`replace`), validity range (UTC + viewer TZ), windows (+ lead time), `Reason`, `Source / Reference`, target overrides (single-plan), warnings (multi-timezone / dropped `executionOverride`) |
| **Create / Edit Connector** (`CloudProvider` / `K8SCluster`) | `ui/src/components/connector-form.tsx` | Action (Create/Update), kind, `namespace/name`, provider/region/auth summary (no secret values) |
| **Delete Connector** | `ui/src/app/(dashboard)/connectors/[kind]/[namespace]/[name]/page.tsx` | Upgrade inline header button swap to `ConfirmDeleteDialog` modal (with `describeConnectorDeletion` in `ui/src/lib/views/delete-confirmation.ts`), aligning with Plan and Exception delete |
| **Delete Plan / Delete Exception / Plan Manual Actions / Restore Data Changes** | Already use modal confirmation dialogs (`ConfirmDeleteDialog`, `PlanActionDialog`, `RestoreChangeDialog`) | Retained as-is |

---

## 4. Web UI Feature 2: Bulk ScheduleException Creation + Reason & Source/Reference

### 4.1 Exception Naming: Single-Plan Literal vs Bulk Auto-Generated (`ui/src/lib/forms/exception-name.ts`)
- Pattern: **`exception-YYYYMMDD-xxxx`**
  - `YYYYMMDD`: UTC date string (deterministic, timezone-independent).
  - `xxxx`: 4 random lowercase alphanumeric characters from `abcdefghijklmnopqrstuvwxyz0123456789` (using `crypto.getRandomValues` when available, `Math.random` fallback).
  - Uniqueness helper `generateUniqueExceptionNames(count, date)`: guarantees all generated names within a bulk batch are distinct.
- **Create mode — Single plan (0 or 1 target plan selected)**:
  - Editable literal `Exception Name` input (e.g., `placeholder="e.g., holiday-override"`, validated as a DNS-1123 subdomain) plus a **`Generate`** button next to the input to populate an `exception-YYYYMMDD-xxxx` name on demand.
  - Submits the exact literal name entered by the user; does **not** silently mutate/regenerate on `409 already_exists` (surfaces the `409` conflict cleanly on the page banner).
  - Literal name state is preserved if the user temporarily selects a second plan (entering bulk mode) and unchecks it back to 1 plan.
- **Create mode — Bulk (2 or more target plans selected)**:
  - Names are **auto-generated** per target plan (`exception-YYYYMMDD-xxxx`) and displayed in a read-only preview list mapped to each target plan (`generated-name → namespace/plan`) with a **"Regenerate Names"** button and per-item Remove action.
  - On `409 already_exists` during bulk submission, regenerates a fresh suffix for that item (up to 3 attempts, matching CLI `maxCreateAttempts = 3`).
- **Edit mode**:
  - Preserves existing read-only `metadata.name` and single `planRef` (bulk only applies to creation).

### 4.2 Multi-Plan Targeting UX (`ui/src/components/exception-form.tsx`)
- In **create mode**, replace single-plan `Combobox` with a **Target Plans** selector supporting 1 or many plans:
  - **Filter controls**: Namespace filter dropdown + search box (matches plan name, namespace, or `key=value` labels — supporting CLI-style label filtering!).
  - **Selectable plan list** with checkboxes showing `namespace/name`, schedule timezone badge, and labels; plus **"Select all matching"** / **"Clear"** buttons and a selected-count badge.
  - Pre-selects `defaultPlanName` + `defaultNamespace` when launched from a plan page (`/exceptions/new?plan=...&namespace=...`).
  - Each created `ScheduleException` is placed in its target plan's own namespace (`plan.metadata.namespace`, matching CLI `create.go:320`), with `spec.planRef = { name: plan.metadata.name, namespace: plan.metadata.namespace }`.
- **Timezone handling for bulk selection**:
  - If all selected plans share the same valid timezone (including single-plan): preserve existing full timezone-aware entry & conversion (`exception-zones.ts`).
  - If selected plans have **different** timezones: lock window entry to **`@plan` (each plan's own timezone)** — matching CLI behavior where windows are evaluated in each plan's configured timezone — and show a clear info banner explaining that windows apply in each target plan's timezone (listing the distinct timezones).
- **Target Overrides in bulk mode**:
  - Available when exactly **1 plan** is selected; hidden with a clear helper note when multiple plans are selected (since target names differ per plan).
- **Bulk Submission & Partial Failure Handling**:
  - Upon confirming in `ConfirmWriteDialog`, submit each plan's `POST /api/v1/exceptions` (retrying `409 already_exists` up to 3x with a new suffix in bulk mode; single-plan mode submits the literal name once without mutating it).
  - If **all succeed**:
    - Single plan → redirect to `/exceptions/{ns}/{name}/edit` (or invoke `onSuccess`, matching existing behavior).
    - Multiple plans → scroll the bulk creation result summary into view, remove all succeeded plans from the active selection (preventing accidental duplicate creation), and show clickable links to each created exception.
  - If **some fail (partial success)**:
    - Stay on page, scroll the per-plan result table into view (Succeeded with clickable links vs Failed with error message), automatically deselect succeeded plans (leaving only failed plans selected with fresh generated names), and offer a **"Retry Failed (N)"** button that rebuilds fresh validated payloads from the current form state so edits made to fix `422` webhook rejections take effect.
- **YAML Preview (`ui/src/lib/yaml/export.ts`)**:
  - Add `exportScheduleExceptionsYaml` outputting multi-document `---\n`-separated YAML manifests when multiple plans are selected (matching CLI `--dry-run -o yaml`).

### 4.3 `Reason` and `Source / Reference` Fields & Table Columns
- **Form inputs (both create & edit modes in `exception-form.tsx`)**:
  - **`Reason`** (`hibernator.ardikabs.com/purpose`): optional text input, placeholder `"e.g., Release freeze, Ramadan support, incident mitigation"`.
  - **`Source / Reference`** (`hibernator.ardikabs.com/reference`): optional text input, placeholder `"Email subject or Slack thread link (e.g., https://...)"` with helper hint text: `"Optional link or identifier such as an email subject, Slack thread URL, or incident ticket."`
  - **Edit mode annotation preservation**: Spread `initialException.metadata.annotations` and update/delete only `hibernator.ardikabs.com/purpose` and `hibernator.ardikabs.com/reference` so `mergeMetadata` on `PUT` never erases unrelated user annotations.
- **Exceptions Overview Table (`ui/src/app/(dashboard)/exceptions/page.tsx`)**:
  - Add **`Reason`** and **`Source / Reference`** columns to the table.
  - If `Source / Reference` starts with `http://` or `https://` (validated via `new URL()`), render as a safe external clickable link (`target="_blank" rel="noopener noreferrer"`); otherwise render as plain text (e.g., email subject). Show `—` when absent.
  - Update search placeholder to `"Exception, plan, reason, reference..."` and extend `ui/src/lib/views/exceptions.ts` helpers (`getExceptionReason`, `getExceptionReference`, `isSafeHttpUrl`, `filterExceptions`).

---

## 5. Verification Plan

- Go unit tests: `internal/api/server/metadata_test.go`, `internal/api/server/exceptions_test.go` (allowlist for `AnnotationReference`, preserve unrelated annotations on PUT, search matches `AnnotationPurpose` and `AnnotationReference`).
- OpenAPI regeneration if schema descriptions change (`make generate-openapi` and `cd ui && npm run generate:api` if needed; no breaking wire changes).
- UI unit/component tests (`cd ui && npm test` + `npm run build` / `tsc --noEmit`):
  - `exception-name.ts` pattern (`^exception-\d{8}-[a-z0-9]{4}$`), uniqueness, collision retry.
  - `ConfirmWriteDialog` rendering, review items, warnings, Cancel/Confirm/Escape behavior.
  - `PlanForm`, `ExceptionForm` (single & bulk, multi-timezone, reason/reference annotation merge, partial failure), `ConnectorForm`, and `ConfirmDeleteDialog` for Connector delete.
  - `exceptions.ts` view helpers (`getExceptionReason`, `getExceptionReference`, `isSafeHttpUrl`, search filtering).
