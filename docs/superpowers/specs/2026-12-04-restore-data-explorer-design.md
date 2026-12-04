# Restore Data Explorer (Web UI)

Status: draft for review · 2026-12-04

## Why

Wakeup restores each target from the plan's restore data: one ConfigMap per plan,
`hibernator-restore-<plan>`, with one entry per target. Hibernation writes it, wakeup reads
it, and almost always nobody needs to touch it.

The rare exception is real and has happened: after a plan hibernated, someone realises an
earlier decision was wrong (a resource should have been left out of the wakeup, or put back
in), and the next wakeup will do the wrong thing unless the restore data is fixed first.
Today that fix needs `kubectl hibernator restore …`, a terminal and cluster credentials.

The console already shows restore data read-only (the Restore Data panel on the plan page).
This adds a page to explore it and make the few fixes that matter, with the same effect as
the CLI.

## Goals

- See every target's restore entry and every resource in it: saved state, whether it was
  captured live, whether it's excluded, whether it's going stale.
- Fix the common mistakes without a terminal: exclude or include a resource for the next
  wakeup, edit one resource's saved state, remove a resource.
- Take a backup of a target's entry and put it back (the weekend partial-run workflow).
- Make it obvious that changing restore data is unusual and what can go wrong, without
  making it sound dangerous: the normal path is safe and needs no edits.

## Non-goals

- Feature parity with the CLI. `restore init` and field-path edits (`patch --set/--remove`)
  stay CLI-only.
- History or undo inside the console. Export is the backup.
- Editing restore data of several plans at once.

## Anti-goals (a failure even if it works)

- A change that silently overwrites someone else's change.
- A change made while the runner is reading or writing the same data.
- Files exported by the console that the CLI can't import, or the reverse.
- A page that reads as alarming for people who only came to look.

## Approaches considered

- **A. Every CLI command as a button**: full parity, but seven write endpoints and forms for
  rarely used tools, and `init` / field paths are easy to misuse from a form.
- **B. A short set of fixes around the real failure (chosen)**: exclude/include, bulk
  exclude, edit state with a diff, remove, export/import. Covers the observed failure and
  the weekend workflow with far less surface.
- **C. View only, plus copyable CLI commands**: no write risk, but on-call still needs a
  terminal, which is the problem we're solving.

## What the user sees

### Entry point

The Restore Data panel on the plan page stays as the summary. Its header gains an
**Open explorer** link to the new page. Each resource row's "Show resources" keeps working;
a resource ID in the panel links straight to that resource in the explorer.

### The page: `/plans/<namespace>/<name>/restore`

Breadcrumb `Status Board / team-a / nightly-shutdown / Restore Data`. The selected target and
resource live in the URL (`?target=api-workloads&resource=default%2FDeployment%2Fapi`) so a link
can be shared and Back works.

```
Restore Data: nightly-shutdown                                   [Refresh]
Saved at hibernation, read at wakeup. Plan is Hibernated; next wakeup Dec 5, 06:00 GMT+7.

⚠️ Changing restore data is rarely needed. … (see "The warning banner")

┌ Targets & resources ─────────────┐┌ api-workloads › default/Deployment/api ──────────┐
│ [Search resources…]  [All ▾]     ││ ● Not live   ⊘ Excluded   Missed 1 capture       │
│                                  ││ Captured Dec 3, 09:10 · Reported Dec 3, 09:10     │
│ ▾ api-workloads   noop   1       ││ Cycle demo-cycle-1                                │
│     default/Deployment/api  ⊘    ││                                                   │
│ ▾ reporting-db    noop   1  ✓    ││ Saved state                       [Copy JSON]     │
│     db-prod-01                   ││ { "replicas": 3, … }                              │
│                                  ││                                                   │
│                                  ││ [Include in next wakeup] [Edit state] [⋯ Remove]  │
└──────────────────────────────────┘└───────────────────────────────────────────────────┘
```

- **Left pane:** targets in plan order, each expandable to its resources. Per target: executor,
  resource count, Restored ✓ when the wakeup already restored it. Per resource: icons for
  excluded (⊘) and stale (missed captures). The filter offers All / Excluded / Stale / Not
  live. Search matches resource IDs.
- **Right pane, target selected:** executor, entry version, cycle, captured at, live or not,
  restored or not, counts (total / excluded / stale), and the target actions: **Export**,
  **Import**, **Choose resources for next wakeup** (bulk).
- **Right pane, resource selected:** the badges, times, the saved state as formatted JSON
  (read-only), and the resource actions.
- Targets in the plan with no entry show "No restore data yet; it's saved at the next
  hibernation." Entries for targets no longer in the plan are listed under "Not in the plan"
  and only offer Export and Remove.
- On a phone the panes stack: the list, then the selected item.

### What each badge means (shown as hover text and in a short legend)

- **Live / Not live:** whether the state was captured while the resource was running. Not
  live means it was captured after it was already down, so it may not describe how it ran.
- **Excluded:** the next wakeup skips this resource. The marker clears by itself at the next
  full hibernation.
- **Missed N captures:** the executor didn't report this resource in the last N hibernations, so
  the next wakeup doesn't restore it. It's removed after 3 missed captures.
- **Restored:** the wakeup already used this target's entry; changes now only matter if the
  plan hibernates and wakes from this same data again.

### The warning banner

Shown at the top of the page to anyone who can change restore data (people who can only read
see the page without it). Uses the warning style (⚠️):

> **Changing restore data is rarely needed.** The next wakeup uses exactly what is saved here.
> A wrong change can leave resources down, bring them back with old settings, or put the plan
> into Error and hold its schedule until someone fixes it. Before you change anything, be sure
> why the saved data is wrong: for example it went stale, someone else is changing it, or an
> earlier error left it incomplete. Left alone, hibernation and wakeup handle this data safely
> on their own.

Every change dialog repeats one line of it, specific to the action, and suggests exporting a
backup first (one click, inside the dialog).

### The changes

All changes open a modal; none apply on a single click.

| Action | Where | What it does | Confirmation |
|---|---|---|---|
| **Exclude from next wakeup** / **Include in next wakeup** | resource | toggles the resource's `excluded` marker | modal stating the effect; reversible, no typing |
| **Choose resources for next wakeup** | target | checklist of the target's resources; saves exclude/include for all of them (the CLI's `prune`, without `--delete`) | modal listing what changes: "2 excluded, 1 included" |
| **Edit state** | resource | JSON editor for the resource's saved state; replaces it | must be a JSON object; a before/after diff is shown and must be confirmed |
| **Remove from restore data** | resource, in ⋯ | deletes the resource's state and status (the CLI's `drop`) | type the resource ID (the delete modal) |
| **Export** | target | downloads the target's entry as `<plan>-<target>.json`, byte-for-byte what `restore export` writes | none (read-only) |
| **Import** | target | replaces the target's entry from a file (the CLI's `restore import`) | shows added / removed / changed resource IDs, refuses a file for another target, type the target name |

After a change the page refreshes, shows a success banner ("Excluded default/Deployment/api
from the next wakeup."), and the plan's Wakeup Readiness reflects it.

### When changes are refused

The buttons are disabled with the reason as hover text, and the server refuses the same
cases:

- **The plan is hibernating or waking up** (the runner is reading or writing this data):
  "Wait until the plan finishes hibernating or waking up."
- **A runner job for the plan is still running**: "Wait until the runner job for this plan
  finishes."
- **Someone else changed the data since the page loaded**: the dialog shows "This restore
  data changed since you opened it. Reload to see the latest, then try again." with a
  "Reload and start over" button that reopens the dialog on the latest data. Nothing is
  written.
- **No permission**: buttons hidden; the page is read-only.
- The plan is **Active** (awake): allowed, but every dialog notes "The plan is awake; this
  data is replaced at its next hibernation, so this change only matters if that doesn't
  happen first."
- The plan is GitOps-managed: **allowed**. The restore ConfigMap is written by the controller
  and isn't in Git, so Argo CD/Flux don't own it.

## How it's built (decided)

- **API** (OpenAPI-first, like the rest of the console):
  - `GET /api/v1/plans/{ns}/{name}/restore` (exists) also returns the ConfigMap's
    `resourceVersion` and who last changed it from the console (`modifiedBy`, `modifiedAt`).
  - `GET /api/v1/plans/{ns}/{name}/restore/targets/{target}/export` returns the raw entry.
  - `POST /api/v1/plans/{ns}/{name}/restore/changes` with one body shape per change:
    `{ "op": "exclude" | "include" | "editState" | "remove" | "import", "target": "...",
    "resourceIds": [...], "state": {...}, "entry": {...}, "resourceVersion": "..." }`.
    A body rather than path parameters because resource IDs contain `/`.
- **Writes** go through the same code paths as the CLI (shared helpers in `internal/restore`,
  so both stay identical), as one ConfigMap update guarded by the `resourceVersion` the page
  read: a mismatch is `409 restore_changed`. A plan in `Hibernating`/`WakingUp` is
  `409 plan_busy`.
- **Who changed it:** each console write stamps the ConfigMap with
  `hibernator.ardikabs.com/restore-modified-by` and `…-modified-at`, shown on the page.
  The API writes with the controller's ServiceAccount, so Kubernetes audit logs alone would
  not say which person it was.
- **Permissions:** new Casbin action `update` on the existing `restore` resource. The
  chart's read-only role keeps `restore get` only; `*` roles get it automatically.
- **Docs:** web-ui.md (new section), rest-api.md, and a cross-link from the CLI restore
  docs.

## Left to the builder

- The JSON diff presentation (line-based is enough).
- Exact layout breakpoints and the legend's placement.
- Test split; the change endpoint needs tests for each op, the conflict, the busy plan, the
  forbidden case and the cross-target import refusal.
