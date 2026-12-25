// How the exception form decides which zone times are typed in, and how it turns what was
// typed into the stored spec. Kept free of React so the rules can be tested directly.
import type { DayOfWeek, OffHourWindow } from "@/lib/api/types";
import type { TimezoneDisplayMode } from "@/components/timezone-context";
import { convertWindow, instantToZonedWall, zonedWallToInstant } from "./zoned-time";

/** A window typed in "the plan's timezone, whatever that is", before or without knowing it. */
export const PLAN_ZONE = "@plan";
export type ZoneRef = string;

export interface WindowDraft {
  start: string;
  end: string;
  daysOfWeek: DayOfWeek[];
  /** The zone the times are written in: an IANA name, or PLAN_ZONE. */
  zone: ZoneRef;
  /** Untouched defaults follow the entry zone as typed values instead of being converted. */
  pristine: boolean;
  /**
   * The window as the spec stored it, while the operator has not edited it. Saving writes it
   * back unchanged, so converting for display with a different reference instant (Valid From
   * moved across a DST change) never shifts a window nobody touched.
   */
  original?: OffHourWindow;
}

function copyWindow(w: OffHourWindow): OffHourWindow {
  return { start: w.start, end: w.end, daysOfWeek: [...w.daysOfWeek] };
}

/** A draft for a window read from a stored exception: in the plan's zone, remembering the original. */
export function loadStoredWindow(w: OffHourWindow): WindowDraft {
  return { ...copyWindow(w), zone: PLAN_ZONE, pristine: false, original: copyWindow(w) };
}

/** Applies an operator's edit: the window is no longer the stored one. */
export function editWindow(draft: WindowDraft, patch: Partial<Omit<WindowDraft, "original">>): WindowDraft {
  const next: WindowDraft = { ...draft, ...patch, pristine: false };
  delete next.original;
  return next;
}

export interface ValidityDraft {
  wall: string;
  zone: string;
}

export interface EntryZones {
  /** Zone the validity period is typed in. */
  validity: string;
  /** Zone windows are typed in: the viewer's zone, or PLAN_ZONE. */
  windows: ZoneRef;
}

/**
 * The Time selector decides: Plan and Both type in the plan's zone, Local in the browser's.
 * Without a known plan zone, validity falls back to the browser's zone and windows stay in the
 * plan's own zone, because there is nothing to convert them to.
 */
export function resolveEntryZones(
  mode: TimezoneDisplayMode,
  viewerTz: string,
  planTz: string | undefined,
): EntryZones {
  if (!planTz) {
    return { validity: viewerTz, windows: PLAN_ZONE };
  }
  if (mode === "viewer") {
    return { validity: viewerTz, windows: viewerTz };
  }
  return { validity: planTz, windows: PLAN_ZONE };
}

export function resolveZone(zone: ZoneRef, planTz: string | undefined): string | undefined {
  return zone === PLAN_ZONE ? planTz : zone;
}

/** Re-expresses a validity time in a new zone, keeping the instant. Unfinished input keeps its text. */
export function reconcileValidity(draft: ValidityDraft, zone: string): ValidityDraft {
  if (draft.zone === zone) {
    return draft;
  }
  const instant = zonedWallToInstant(draft.wall, draft.zone);
  if (!instant.ok) {
    return { wall: draft.wall, zone };
  }
  return { wall: instantToZonedWall(instant.iso, zone), zone };
}

function sameDraft(a: WindowDraft, b: WindowDraft): boolean {
  return (
    a.zone === b.zone &&
    a.start === b.start &&
    a.end === b.end &&
    a.pristine === b.pristine &&
    a.daysOfWeek.length === b.daysOfWeek.length &&
    a.daysOfWeek.every((day, i) => day === b.daysOfWeek[i])
  );
}

/** How an unedited stored window reads in the target zone at refMs; the original itself if that is not exact. */
function showOriginal(original: OffHourWindow, target: ZoneRef, planTz: string | undefined, refMs: number): WindowDraft {
  const inPlanZone: WindowDraft = { ...copyWindow(original), zone: PLAN_ZONE, pristine: false, original };
  const to = resolveZone(target, planTz);
  if (target === PLAN_ZONE || !planTz || !to || to === planTz) {
    return inPlanZone;
  }
  const converted = convertWindow(original, planTz, to, refMs);
  if (!converted?.exact) {
    return inPlanZone;
  }
  return { ...converted.window, zone: target, pristine: false, original };
}

/**
 * Moves windows into the current entry zone. Untouched defaults are relabelled; typed windows
 * are converted when that is exact and otherwise stay in the zone they were typed in. Unedited
 * stored windows are always shown from the stored original at the current reference instant.
 */
export function reconcileWindows(
  drafts: WindowDraft[],
  target: ZoneRef,
  planTz: string | undefined,
  refMs: number,
): WindowDraft[] {
  let changed = false;
  const next = drafts.map((draft) => {
    if (draft.original) {
      const shown = showOriginal(draft.original, target, planTz, refMs);
      if (sameDraft(shown, draft)) {
        return draft;
      }
      changed = true;
      return shown;
    }
    if (draft.zone === target) {
      return draft;
    }
    if (draft.pristine) {
      changed = true;
      return { ...draft, zone: target };
    }
    const from = resolveZone(draft.zone, planTz);
    const to = resolveZone(target, planTz);
    if (!from || !to) {
      return draft;
    }
    const converted = convertWindow(draft, from, to, refMs);
    if (!converted?.exact) {
      return draft;
    }
    changed = true;
    return { ...converted.window, zone: target, pristine: false };
  });
  return changed ? next : drafts;
}

export type StoredWindowsResult =
  | { ok: true; windows: OffHourWindow[] }
  | { ok: false; index: number; reason: "plan-unknown" | "inexact" | "invalid" };

/** The windows as the spec stores them: in the plan's timezone. Unedited windows come back as stored. */
export function toStoredWindows(
  drafts: WindowDraft[],
  planTz: string | undefined,
  refMs: number,
): StoredWindowsResult {
  const windows: OffHourWindow[] = [];
  for (let index = 0; index < drafts.length; index += 1) {
    const draft = drafts[index];
    if (draft.original) {
      windows.push(copyWindow(draft.original));
      continue;
    }
    const plain: OffHourWindow = {
      start: draft.start.trim(),
      end: draft.end.trim(),
      daysOfWeek: [...draft.daysOfWeek],
    };
    const from = resolveZone(draft.zone, planTz);
    if (draft.zone === PLAN_ZONE || from === planTz) {
      windows.push(plain);
      continue;
    }
    if (!planTz || !from) {
      return { ok: false, index, reason: "plan-unknown" };
    }
    const converted = convertWindow(plain, from, planTz, refMs);
    if (!converted) {
      return { ok: false, index, reason: "invalid" };
    }
    if (!converted.exact) {
      return { ok: false, index, reason: "inexact" };
    }
    windows.push(converted.window);
  }
  return { ok: true, windows };
}

/**
 * Rewrites one window in the plan's zone, for a window that cannot be converted exactly. The
 * start time and its days carry over; the operator checks the end days the form then shows.
 */
export function moveWindowToPlanZone(
  draft: WindowDraft,
  planTz: string | undefined,
  refMs: number,
): WindowDraft {
  if (draft.original) {
    return { ...copyWindow(draft.original), zone: PLAN_ZONE, pristine: false, original: draft.original };
  }
  const from = resolveZone(draft.zone, planTz);
  if (draft.zone === PLAN_ZONE || !from || !planTz) {
    return { ...draft, zone: PLAN_ZONE };
  }
  const converted = convertWindow(draft, from, planTz, refMs);
  if (!converted) {
    return { ...draft, zone: PLAN_ZONE };
  }
  return { ...converted.window, zone: PLAN_ZONE, pristine: false };
}

/**
 * Transitions windows to `PLAN_ZONE` when no single shared plan timezone is active
 * (for example, entering multi-timezone bulk selection, clearing all selected plans,
 * or targeting a plan whose timezone is unknown).
 *
 * Pristine defaults are relabelled without shifting; edited windows in a viewer timezone
 * are converted via `prevPlanTz` first (when known) so toggling back to that single plan
 * round-trips cleanly without double-shifting, and no window can remain stranded in a
 * viewer timezone when `planTz` is undefined.
 */
export function dropPlanTimezoneWindows(
  drafts: WindowDraft[],
  prevPlanTz: string | undefined,
  refMs: number,
): WindowDraft[] {
  let changed = false;
  const next = drafts.map((draft) => {
    if (draft.zone === PLAN_ZONE) {
      return draft;
    }
    changed = true;
    if (draft.pristine) {
      return { ...draft, zone: PLAN_ZONE };
    }
    return moveWindowToPlanZone(draft, prevPlanTz, refMs);
  });
  return changed ? next : drafts;
}
