// View logic for the restore data explorer: filtering the target/resource tree, deciding when
// edits are offered, validating drafts and imports, and wording the outcome of a change.
// The server stays the authority on every rule here (internal/api/server/restore_changes.go).
import type {
  CurrentUserResponse,
  ParsedApiError,
  PlanPhase,
  RestoreChangeRequest,
  RestoreResource,
  RestoreTarget,
} from "@/lib/api/types";
import { canonicalJson } from "@/lib/views/json-diff";

export type ResourceFilter = "all" | "excluded" | "stale" | "notLive";

function matchesFilter(target: RestoreTarget, resource: RestoreResource, filter: ResourceFilter): boolean {
  switch (filter) {
    case "excluded":
      return resource.excluded;
    case "stale":
      return resource.staleCount > 0;
    case "notLive":
      return !target.isLive;
    default:
      return true;
  }
}

/**
 * Narrows the tree to resources matching the filter and a case-insensitive id search. Targets
 * with no match are dropped, except when nothing is being filtered, so empty targets stay visible.
 */
export function filterRestoreTree(targets: RestoreTarget[], filter: ResourceFilter, query: string): RestoreTarget[] {
  const needle = query.trim().toLowerCase();
  if (filter === "all" && needle === "") {
    return targets;
  }
  return targets
    .map((target) => ({
      ...target,
      resources: target.resources.filter(
        (r) => matchesFilter(target, r, filter) && (needle === "" || r.id.toLowerCase().includes(needle)),
      ),
    }))
    .filter((target) => target.resources.length > 0);
}

export interface ExplorerSelection {
  target?: string;
  resource?: string;
}

export function readExplorerSelection(params: URLSearchParams): ExplorerSelection {
  const sel: ExplorerSelection = {};
  const target = params.get("target");
  const resource = params.get("resource");
  if (target) {
    sel.target = target;
  }
  if (resource) {
    sel.resource = resource;
  }
  return sel;
}

export function explorerSelectionHref(base: string, sel: ExplorerSelection): string {
  const params = new URLSearchParams();
  if (sel.target) {
    params.set("target", sel.target);
  }
  if (sel.resource) {
    params.set("resource", sel.resource);
  }
  const query = params.toString();
  return query ? `${base}?${query}` : base;
}

export interface RestoreChangeAvailability {
  allowed: boolean;
  /** Why changes are unavailable right now. Absent when the user simply lacks permission. */
  reason?: string;
  /** A caution to show beside the edit controls. */
  note?: string;
}

/**
 * Whether restore data can be changed now. A runner job that is still running can write the data
 * after the plan has left Hibernating or WakingUp, so any running execution blocks changes too.
 */
export function restoreChangeAvailability(
  phase: PlanPhase | undefined,
  canUpdate: boolean,
  executions: readonly { state: string }[] = [],
): RestoreChangeAvailability {
  if (!canUpdate) {
    return { allowed: false };
  }
  if (phase === "Hibernating" || phase === "WakingUp") {
    return { allowed: false, reason: "Wait until the plan finishes hibernating or waking up." };
  }
  if (executions.some((e) => e.state === "Running")) {
    return { allowed: false, reason: "Wait until the runner job for this plan finishes." };
  }
  if (phase === "Active") {
    return {
      allowed: true,
      note: "The plan is awake; this data is replaced at its next hibernation, so this change only matters if that doesn't happen first.",
    };
  }
  return { allowed: true };
}

/** Whether the user may change restore data in at least one namespace, from /me. */
export function canUpdateRestore(me: CurrentUserResponse | null): boolean {
  const rule = me?.permissions.rules.find((r) => r.resource === "restore");
  return Boolean(rule?.actions.some((a) => a === "update" || a === "*"));
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export type StateDraftResult = { ok: true; state: Record<string, unknown> } | { ok: false; error: string };

export function parseStateDraft(text: string): StateDraftResult {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch (e) {
    return { ok: false, error: `Enter valid JSON: ${e instanceof Error ? e.message : String(e)}` };
  }
  if (!isPlainObject(parsed)) {
    return { ok: false, error: 'The saved state must be a JSON object, like { "replicas": 3 }.' };
  }
  return { ok: true, state: parsed };
}

export type ImportFileResult = { ok: true; entry: Record<string, unknown> } | { ok: false; error: string };

/** Reads a target's exported restore entry (the checks of restore.ParseBackup). */
export function parseImportFile(text: string, target: string): ImportFileResult {
  const notAnExport: ImportFileResult = { ok: false, error: "This file isn't a restore data export." };
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return notAnExport;
  }
  if (!isPlainObject(parsed) || typeof parsed.target !== "string" || parsed.target === "") {
    return notAnExport;
  }
  if (parsed.target !== target) {
    return { ok: false, error: `This file is for target ${parsed.target}, not ${target}.` };
  }
  // An entry with no state would empty the target. `"state": {}` is explicit and stays allowed.
  if (!isPlainObject(parsed.state)) {
    return { ok: false, error: "This file has no saved state to import." };
  }
  return { ok: true, entry: parsed };
}

export interface EntryDiff {
  added: string[];
  removed: string[];
  changed: string[];
}

/** Which resources an import would add, drop or rewrite. Sorted, like restore.DiffResourceIDs. */
export function diffEntryResources(current: RestoreTarget, incoming: Record<string, unknown>): EntryDiff {
  const incomingState = isPlainObject(incoming.state) ? incoming.state : {};
  const currentState = new Map(current.resources.map((r) => [r.id, canonicalJson(r.state)]));
  const added: string[] = [];
  const changed: string[] = [];
  for (const [id, value] of Object.entries(incomingState)) {
    const before = currentState.get(id);
    if (before === undefined) {
      added.push(id);
    } else if (before !== canonicalJson(value)) {
      changed.push(id);
    }
  }
  const removed = [...currentState.keys()].filter((id) => !Object.hasOwn(incomingState, id));
  return { added: added.sort(), removed: removed.sort(), changed: changed.sort() };
}

function resourcesPhrase(ids: string[]): string {
  return ids.length === 1 ? ids[0] : `${ids.length} resources`;
}

export function describeRestoreChangeResult(op: RestoreChangeRequest["op"], target: string, ids: string[]): string {
  switch (op) {
    case "exclude":
      return `Excluded ${resourcesPhrase(ids)} from the next wakeup.`;
    case "include":
      return `Included ${resourcesPhrase(ids)} in the next wakeup.`;
    case "keepOnly":
      return `Updated which resources the next wakeup brings back for ${target}.`;
    case "editState":
      return `Saved the new state of ${resourcesPhrase(ids)}.`;
    case "remove":
      return `Removed ${resourcesPhrase(ids)} from the restore data.`;
    case "import":
      return `Imported the restore data for ${target}.`;
  }
}

export function describeRestoreChangeError(err: ParsedApiError): string {
  if (err.status === 403) {
    return "You don't have permission to change restore data for this plan.";
  }
  return err.message;
}

/** A change dialog together with the restore data version that was current when it opened. */
export type OpenedDialog<T> = T & { resourceVersion: string };

/**
 * Records the version the page had read when a dialog opened. Changes from that dialog send this
 * version, not the page's latest, so a reload while the dialog is open can't turn the draft into a
 * silent overwrite: the server answers 409 `restore_changed` instead.
 */
export function openRestoreDialog<T extends object>(dialog: T, resourceVersion: string): OpenedDialog<T> {
  return { ...dialog, resourceVersion };
}

export function restoreChangeRequest(
  change: Omit<RestoreChangeRequest, "resourceVersion">,
  openedAt: string,
): RestoreChangeRequest {
  return { ...change, resourceVersion: openedAt };
}
