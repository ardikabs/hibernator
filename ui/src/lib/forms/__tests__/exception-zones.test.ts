import { describe, expect, it } from "vitest";
import type { DayOfWeek } from "@/lib/api/types";
import {
  moveWindowToPlanZone,
  PLAN_ZONE,
  reconcileValidity,
  reconcileWindows,
  resolveEntryZones,
  toStoredWindows,
  editWindow,
  loadStoredWindow,
  type WindowDraft,
} from "../exception-zones";

const weekdays: DayOfWeek[] = ["MON", "TUE", "WED", "THU", "FRI"];
const winter = Date.UTC(2026, 11, 3, 12);

function draft(partial: Partial<WindowDraft>): WindowDraft {
  return { start: "20:00", end: "06:00", daysOfWeek: weekdays, zone: PLAN_ZONE, pristine: false, ...partial };
}

describe("resolveEntryZones", () => {
  it("types in the plan's zone for Plan and Both, and in the browser's for Local", () => {
    expect(resolveEntryZones("plan", "Asia/Jakarta", "Europe/Berlin")).toEqual({ validity: "Europe/Berlin", windows: PLAN_ZONE });
    expect(resolveEntryZones("both", "Asia/Jakarta", "Europe/Berlin")).toEqual({ validity: "Europe/Berlin", windows: PLAN_ZONE });
    expect(resolveEntryZones("viewer", "Asia/Jakarta", "Europe/Berlin")).toEqual({ validity: "Asia/Jakarta", windows: "Asia/Jakarta" });
  });

  it("falls back to the browser's zone for validity, and the plan's own zone for windows, without a known plan", () => {
    for (const mode of ["plan", "both", "viewer"] as const) {
      expect(resolveEntryZones(mode, "Asia/Jakarta", undefined)).toEqual({ validity: "Asia/Jakarta", windows: PLAN_ZONE });
    }
  });
});

describe("reconcileValidity", () => {
  it("keeps the instant when the zone changes", () => {
    expect(reconcileValidity({ wall: "2026-12-03T02:00", zone: "UTC" }, "Asia/Jakarta")).toEqual({
      wall: "2026-12-03T09:00",
      zone: "Asia/Jakarta",
    });
  });

  it("keeps half-typed text as it is", () => {
    expect(reconcileValidity({ wall: "2026-12-0", zone: "UTC" }, "Asia/Jakarta")).toEqual({ wall: "2026-12-0", zone: "Asia/Jakarta" });
  });

  it("returns the same draft when nothing changes", () => {
    const same = { wall: "2026-12-03T02:00", zone: "UTC" };
    expect(reconcileValidity(same, "UTC")).toBe(same);
  });
});

describe("reconcileWindows", () => {
  it("relabels untouched defaults instead of converting them", () => {
    const drafts = [draft({ start: "00:00", end: "23:59", pristine: true })];
    expect(reconcileWindows(drafts, "Asia/Jakarta", "Europe/Berlin", winter)).toEqual([
      draft({ start: "00:00", end: "23:59", pristine: true, zone: "Asia/Jakarta" }),
    ]);
  });

  it("converts typed windows into the new zone when that is exact", () => {
    // Berlin 14:00-00:00 is Jakarta 20:00-06:00 in winter.
    const drafts = [draft({ start: "14:00", end: "00:00" })];
    expect(reconcileWindows(drafts, "Asia/Jakarta", "Europe/Berlin", winter)).toEqual([
      draft({ start: "20:00", end: "06:00", zone: "Asia/Jakarta" }),
    ]);
  });

  it("leaves a window in its zone when converting it would not be exact", () => {
    // Berlin 16:00-23:00 MON-FRI: in Jakarta the start stays on MON-FRI but the end moves to TUE-SAT.
    const drafts = [draft({ start: "16:00", end: "23:00" })];
    expect(reconcileWindows(drafts, "Asia/Jakarta", "Europe/Berlin", winter)).toBe(drafts);
  });

  it("cannot convert without knowing the plan's zone", () => {
    const drafts = [draft({ start: "14:00", end: "00:00" })];
    expect(reconcileWindows(drafts, "Asia/Jakarta", undefined, winter)).toBe(drafts);
  });

  it("returns the same array when nothing changes", () => {
    const drafts = [draft({})];
    expect(reconcileWindows(drafts, PLAN_ZONE, "Europe/Berlin", winter)).toBe(drafts);
  });
});

describe("toStoredWindows", () => {
  it("stores plan-zone windows as typed", () => {
    expect(toStoredWindows([draft({ start: " 8:00 ", end: "20:00" })], "Europe/Berlin", winter)).toEqual({
      ok: true,
      windows: [{ start: "8:00", end: "20:00", daysOfWeek: weekdays }],
    });
  });

  it("converts windows typed in another zone into the plan's zone", () => {
    expect(toStoredWindows([draft({ zone: "Asia/Jakarta" })], "Europe/Berlin", winter)).toEqual({
      ok: true,
      windows: [{ start: "14:00", end: "00:00", daysOfWeek: weekdays }],
    });
  });

  it("refuses a window that cannot be stored exactly, naming which one", () => {
    const drafts = [draft({}), draft({ zone: "Asia/Jakarta", start: "22:00", end: "05:00" })];
    expect(toStoredWindows(drafts, "Europe/Berlin", winter)).toEqual({ ok: false, index: 1, reason: "inexact" });
  });

  it("refuses to convert when the plan's zone is unknown", () => {
    expect(toStoredWindows([draft({ zone: "Asia/Jakarta" })], undefined, winter)).toEqual({
      ok: false,
      index: 0,
      reason: "plan-unknown",
    });
  });

  it("reports unreadable times in a window that needs converting", () => {
    expect(toStoredWindows([draft({ zone: "Asia/Jakarta", start: "nope" })], "Europe/Berlin", winter)).toEqual({
      ok: false,
      index: 0,
      reason: "invalid",
    });
  });

  it("round-trips an edited exception: shown in the viewer's zone, stored back unchanged", () => {
    const stored = [
      { start: "14:00", end: "00:00", daysOfWeek: weekdays },
      { start: "16:00", end: "23:00", daysOfWeek: weekdays },
    ];
    const loaded = stored.map((w) => draft({ ...w }));
    const shown = reconcileWindows(loaded, "Asia/Jakarta", "Europe/Berlin", winter);
    expect(shown[0].zone).toBe("Asia/Jakarta");
    expect(shown[1].zone).toBe(PLAN_ZONE);
    expect(toStoredWindows(shown, "Europe/Berlin", winter)).toEqual({ ok: true, windows: stored });
  });
});

describe("moveWindowToPlanZone", () => {
  it("carries the start time and days over into the plan's zone", () => {
    const moved = moveWindowToPlanZone(draft({ zone: "Asia/Jakarta", start: "22:00", end: "05:00" }), "Europe/Berlin", winter);
    expect(moved).toEqual(draft({ start: "16:00", end: "23:00", zone: PLAN_ZONE }));
  });

  it("only relabels when there is nothing to convert", () => {
    expect(moveWindowToPlanZone(draft({ zone: "Asia/Jakarta" }), undefined, winter)).toEqual(draft({ zone: PLAN_ZONE }));
  });
});

describe("windows loaded from a stored exception", () => {
  // Plan in New York; viewer in Jakarta. New York is UTC-5 in January and UTC-4 in July.
  const plan = "America/New_York";
  const viewer = "Asia/Jakarta";
  const january = Date.UTC(2027, 0, 15, 12);
  const july = Date.UTC(2027, 6, 15, 12);
  const stored = [
    // Jakarta 18:00-22:00 in January, 17:00-21:00 in July.
    { start: "06:00", end: "10:00", daysOfWeek: ["MON", "TUE"] as DayOfWeek[] },
    { start: "07:30", end: "11:00", daysOfWeek: weekdays },
  ];
  const loaded = (): WindowDraft[] => stored.map((w) => loadStoredWindow(w));

  it("keeps the stored window on the draft", () => {
    expect(loadStoredWindow(stored[0])).toEqual({
      ...stored[0],
      zone: PLAN_ZONE,
      pristine: false,
      original: stored[0],
    });
  });

  it("stores untouched windows unchanged after Valid From moves across a DST change", () => {
    const shown = reconcileWindows(loaded(), viewer, plan, january);
    expect(shown.every((w) => w.zone === viewer)).toBe(true);
    // Valid From now in July: the conversion offsets differ by an hour.
    expect(toStoredWindows(shown, plan, july)).toEqual({ ok: true, windows: stored });
  });

  it("shows untouched windows at the current Valid From, not the one they were first shown at", () => {
    const inJanuary = reconcileWindows(loaded(), viewer, plan, january);
    expect(inJanuary[0]).toMatchObject({ start: "18:00", end: "22:00", zone: viewer });
    const inJuly = reconcileWindows(inJanuary, viewer, plan, july);
    expect(inJuly[0]).toMatchObject({ start: "17:00", end: "21:00", zone: viewer, original: stored[0] });
    expect(reconcileWindows(inJuly, viewer, plan, july)).toBe(inJuly);
  });

  it("stores untouched windows unchanged through time-mode toggles at different references", () => {
    let drafts = reconcileWindows(loaded(), viewer, plan, january);
    drafts = reconcileWindows(drafts, PLAN_ZONE, plan, july);
    expect(drafts.map(({ start, end, daysOfWeek }) => ({ start, end, daysOfWeek }))).toEqual(stored);
    drafts = reconcileWindows(drafts, viewer, plan, july);
    drafts = reconcileWindows(drafts, PLAN_ZONE, plan, january);
    expect(toStoredWindows(drafts, plan, july)).toEqual({ ok: true, windows: stored });
  });

  it("converts an edited window with the current reference and keeps untouched ones as stored", () => {
    const shown = reconcileWindows(loaded(), viewer, plan, january);
    const edited = shown.map((w, i) => (i === 0 ? editWindow(w, { start: "21:00", end: "23:00" }) : w));
    expect(edited[0].original).toBeUndefined();
    // Jakarta 21:00-23:00 MON-TUE in July is New York 10:00-12:00 MON-TUE (UTC-4).
    expect(toStoredWindows(edited, plan, july)).toEqual({
      ok: true,
      windows: [{ start: "10:00", end: "12:00", daysOfWeek: ["MON", "TUE"] }, stored[1]],
    });
  });

  it("stores the remaining originals after one is removed and a new one added", () => {
    const shown = reconcileWindows(loaded(), viewer, plan, january);
    const next: WindowDraft[] = [
      shown[1],
      { start: "00:00", end: "23:59", daysOfWeek: ["SAT", "SUN"], zone: PLAN_ZONE, pristine: true },
    ];
    expect(toStoredWindows(next, plan, july)).toEqual({
      ok: true,
      windows: [stored[1], { start: "00:00", end: "23:59", daysOfWeek: ["SAT", "SUN"] }],
    });
  });

  it("moves an untouched window back to the plan's zone exactly as stored", () => {
    const shown = reconcileWindows(loaded(), viewer, plan, january);
    const moved = moveWindowToPlanZone(shown[0], plan, july);
    expect(moved).toEqual({ ...stored[0], zone: PLAN_ZONE, pristine: false, original: stored[0] });
    expect(toStoredWindows([moved], plan, july)).toEqual({ ok: true, windows: [stored[0]] });
  });
});

