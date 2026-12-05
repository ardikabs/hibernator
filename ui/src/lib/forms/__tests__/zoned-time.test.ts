import { describe, expect, it } from "vitest";
import type { OffHourWindow } from "@/lib/api/types";
import {
  convertWindow,
  describeWindow,
  formatShift,
  findOffsetChange,
  formatDays,
  instantToZonedWall,
  shiftDays,
  zonedWallToInstant,
} from "../zoned-time";

describe("zonedWallToInstant", () => {
  it("reads a wall time in the given zone", () => {
    expect(zonedWallToInstant("2026-12-03T09:00", "Asia/Jakarta")).toEqual({ ok: true, iso: "2026-12-03T02:00:00.000Z" });
    expect(zonedWallToInstant("2026-12-03T09:00", "UTC")).toEqual({ ok: true, iso: "2026-12-03T09:00:00.000Z" });
    expect(zonedWallToInstant("2026-07-01T09:00", "Europe/Berlin")).toEqual({ ok: true, iso: "2026-07-01T07:00:00.000Z" });
    expect(zonedWallToInstant("2026-12-03T05:30", "Asia/Kolkata")).toEqual({ ok: true, iso: "2026-12-03T00:00:00.000Z" });
  });

  it("rejects a wall time that does not exist because clocks jump forward", () => {
    // Berlin skips 02:00-03:00 on 2026-03-29.
    expect(zonedWallToInstant("2026-03-29T02:30", "Europe/Berlin")).toEqual({ ok: false, reason: "nonexistent" });
    // New York skips 02:00-03:00 on 2026-03-08.
    expect(zonedWallToInstant("2026-03-08T02:15", "America/New_York")).toEqual({ ok: false, reason: "nonexistent" });
  });

  it("takes the earlier instant for a wall time that happens twice because clocks go back", () => {
    // Berlin repeats 02:00-03:00 on 2026-10-25: first at UTC+2, then at UTC+1.
    expect(zonedWallToInstant("2026-10-25T02:30", "Europe/Berlin")).toEqual({ ok: true, iso: "2026-10-25T00:30:00.000Z" });
    expect(zonedWallToInstant("2026-11-01T01:30", "America/New_York")).toEqual({ ok: true, iso: "2026-11-01T05:30:00.000Z" });
  });

  it.each(["", "2026-02-30T10:00", "2026-12-03T24:00", "2026-12-03 10:00", "yesterday"])("rejects %j", (value) => {
    expect(zonedWallToInstant(value, "UTC")).toEqual({ ok: false, reason: "invalid" });
  });

  it("accepts seconds from datetime-local inputs", () => {
    expect(zonedWallToInstant("2026-12-03T09:00:00", "Asia/Jakarta")).toEqual({ ok: true, iso: "2026-12-03T02:00:00.000Z" });
  });
});

describe("instantToZonedWall", () => {
  it("shows an instant as a wall time in the zone", () => {
    expect(instantToZonedWall("2026-12-03T02:00:00Z", "Asia/Jakarta")).toBe("2026-12-03T09:00");
    expect(instantToZonedWall("2026-12-03T02:00:00Z", "America/New_York")).toBe("2026-12-02T21:00");
    expect(instantToZonedWall("2026-10-25T00:30:00Z", "Europe/Berlin")).toBe("2026-10-25T02:30");
  });

  it("returns an empty string for an invalid instant", () => {
    expect(instantToZonedWall("nope", "UTC")).toBe("");
  });

  it("round-trips with zonedWallToInstant, except across a clocks-back repeat", () => {
    const zones = ["UTC", "Asia/Jakarta", "Europe/Berlin", "America/New_York", "Asia/Kolkata", "Australia/Lord_Howe"];
    for (const tz of zones) {
      for (const iso of ["2026-01-15T03:45:00.000Z", "2026-07-15T21:10:00.000Z", "2026-12-31T23:59:00.000Z"]) {
        const wall = instantToZonedWall(iso, tz);
        expect(zonedWallToInstant(wall, tz)).toEqual({ ok: true, iso });
      }
    }
  });
});

describe("shiftDays and formatDays", () => {
  it("moves days forward and back, wrapping the week, in Monday-first order", () => {
    expect(shiftDays(["MON", "TUE", "WED", "THU", "FRI"], -1)).toEqual(["MON", "TUE", "WED", "THU", "SUN"]);
    expect(shiftDays(["SAT", "SUN"], 1)).toEqual(["MON", "SUN"]);
    expect(shiftDays(["MON"], 0)).toEqual(["MON"]);
  });

  it("formats day sets as ranges, wrapping the week where that reads better", () => {
    expect(formatDays(["MON", "TUE", "WED", "THU", "FRI"])).toBe("MON–FRI");
    expect(formatDays(["MON", "TUE", "WED", "THU", "SUN"])).toBe("SUN–THU");
    expect(formatDays(["SAT", "SUN"])).toBe("SAT, SUN");
    expect(formatDays(["MON", "WED", "FRI"])).toBe("MON, WED, FRI");
    expect(formatDays(["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"])).toBe("every day");
    expect(formatDays([])).toBe("no days");
  });
});

describe("convertWindow", () => {
  const winter = Date.UTC(2026, 11, 3, 12);
  const weekdays = ["MON", "TUE", "WED", "THU", "FRI"] as OffHourWindow["daysOfWeek"];

  it("keeps a window as-is when the zones match", () => {
    const win: OffHourWindow = { start: "8:00", end: "20:00", daysOfWeek: weekdays };
    expect(convertWindow(win, "Asia/Jakarta", "Asia/Jakarta", winter)).toEqual({
      exact: true,
      window: win,
      startDays: weekdays,
      endDays: weekdays,
    });
  });

  it("converts a window whose start and end stay on the same days", () => {
    // Jakarta 20:00-06:00 is Berlin 14:00-00:00 in winter (6 hours behind).
    const result = convertWindow({ start: "20:00", end: "06:00", daysOfWeek: weekdays }, "Asia/Jakarta", "Europe/Berlin", winter);
    expect(result).toEqual({
      exact: true,
      window: { start: "14:00", end: "00:00", daysOfWeek: weekdays },
      startDays: weekdays,
      endDays: weekdays,
    });
  });

  it("shifts the days when both ends cross midnight", () => {
    // Jakarta 02:00-05:00 MON-FRI is Berlin 20:00-23:00 SUN-THU.
    const result = convertWindow({ start: "02:00", end: "05:00", daysOfWeek: weekdays }, "Asia/Jakarta", "Europe/Berlin", winter);
    expect(result).toEqual({
      exact: true,
      window: { start: "20:00", end: "23:00", daysOfWeek: ["MON", "TUE", "WED", "THU", "SUN"] },
      startDays: ["MON", "TUE", "WED", "THU", "SUN"],
      endDays: ["MON", "TUE", "WED", "THU", "SUN"],
    });
  });

  it("reports a window it cannot store exactly, because start and end land on different days", () => {
    // Jakarta 22:00-05:00: the start stays on MON-FRI in Berlin (16:00), the end moves to SUN-THU (23:00).
    const result = convertWindow({ start: "22:00", end: "05:00", daysOfWeek: weekdays }, "Asia/Jakarta", "Europe/Berlin", winter);
    expect(result).toEqual({
      exact: false,
      window: { start: "16:00", end: "23:00", daysOfWeek: weekdays },
      startDays: weekdays,
      endDays: ["MON", "TUE", "WED", "THU", "SUN"],
    });
  });

  it("converts any window that runs every day, since shifting all seven days changes nothing", () => {
    const every = ["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"] as OffHourWindow["daysOfWeek"];
    const result = convertWindow({ start: "22:00", end: "05:00", daysOfWeek: every }, "Asia/Jakarta", "Europe/Berlin", winter);
    expect(result).toMatchObject({ exact: true, window: { start: "16:00", end: "23:00", daysOfWeek: every } });
  });

  it("uses the offset at the reference instant, so daylight saving counts", () => {
    const summer = Date.UTC(2026, 6, 1, 12);
    const result = convertWindow({ start: "20:00", end: "06:00", daysOfWeek: weekdays }, "Asia/Jakarta", "Europe/Berlin", summer);
    expect(result).toMatchObject({ exact: true, window: { start: "15:00", end: "01:00" } });
  });

  it("handles half-hour offsets", () => {
    const result = convertWindow({ start: "00:15", end: "06:00", daysOfWeek: ["MON"] }, "UTC", "Asia/Kolkata", winter);
    expect(result).toMatchObject({ exact: true, window: { start: "05:45", end: "11:30", daysOfWeek: ["MON"] } });
  });

  it("returns null for a window it cannot read", () => {
    expect(convertWindow({ start: "25:00", end: "06:00", daysOfWeek: weekdays }, "UTC", "Asia/Jakarta", winter)).toBeNull();
    expect(convertWindow({ start: "", end: "06:00", daysOfWeek: weekdays }, "UTC", "Asia/Jakarta", winter)).toBeNull();
  });

  it("round-trips exactly: converting there and back gives the stored window", () => {
    const zones = ["UTC", "Asia/Jakarta", "Europe/Berlin", "America/New_York", "Asia/Kolkata"];
    const stored: OffHourWindow[] = [
      { start: "20:00", end: "06:00", daysOfWeek: weekdays },
      { start: "00:00", end: "23:59", daysOfWeek: ["SAT", "SUN"] },
      { start: "22:30", end: "04:15", daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"] },
      { start: "12:00", end: "13:00", daysOfWeek: ["WED"] },
    ];
    for (const plan of zones) {
      for (const viewer of zones) {
        for (const win of stored) {
          const there = convertWindow(win, plan, viewer, winter);
          if (!there?.exact) {
            continue;
          }
          const back = convertWindow(there.window, viewer, plan, winter);
          expect(back?.exact).toBe(true);
          expect(back?.window).toEqual(win);
        }
      }
    }
  });
});

describe("findOffsetChange", () => {
  it("finds the moment the gap between two zones changes", () => {
    // Berlin moves to summer time at 2026-03-29T01:00Z; Jakarta has no daylight saving.
    const change = findOffsetChange("Asia/Jakarta", "Europe/Berlin", Date.UTC(2026, 2, 20), Date.UTC(2026, 3, 10));
    expect(change).toEqual({ atMs: Date.UTC(2026, 2, 29, 1), beforeMinutes: -360, afterMinutes: -300 });
  });

  it("returns null when the gap holds for the whole period", () => {
    expect(findOffsetChange("Asia/Jakarta", "Europe/Berlin", Date.UTC(2026, 11, 1), Date.UTC(2027, 0, 31))).toBeNull();
    expect(findOffsetChange("Europe/Berlin", "Europe/Paris", Date.UTC(2026, 0, 1), Date.UTC(2026, 11, 31))).toBeNull();
  });

  it("notices zones that change on different dates", () => {
    // New York changes on 2026-03-08, Berlin on 2026-03-29: the first change is New York's.
    const change = findOffsetChange("America/New_York", "Europe/Berlin", Date.UTC(2026, 2, 1), Date.UTC(2026, 3, 30));
    expect(change?.atMs).toBe(Date.UTC(2026, 2, 8, 7));
  });

  it("returns null for an empty or reversed period", () => {
    expect(findOffsetChange("UTC", "Europe/Berlin", Date.UTC(2026, 3, 1), Date.UTC(2026, 2, 1))).toBeNull();
  });
});

describe("describeWindow and formatShift", () => {
  const winter = Date.UTC(2026, 11, 3, 12);
  const weekdays = ["MON", "TUE", "WED", "THU", "FRI"] as OffHourWindow["daysOfWeek"];

  it("reads compactly when both events share their days", () => {
    const converted = convertWindow({ start: "20:00", end: "06:00", daysOfWeek: weekdays }, "Asia/Jakarta", "Europe/Berlin", winter);
    expect(describeWindow(converted!)).toBe("14:00–00:00, MON–FRI");
  });

  it("spells out the days of each event when they differ", () => {
    const converted = convertWindow({ start: "22:00", end: "05:00", daysOfWeek: weekdays }, "Asia/Jakarta", "Europe/Berlin", winter);
    expect(describeWindow(converted!)).toBe("hibernates 16:00 MON–FRI, wakes 23:00 SUN–THU");
  });

  it("formats offset changes", () => {
    expect(formatShift(60)).toBe("1 hour");
    expect(formatShift(-30)).toBe("30 minutes");
    expect(formatShift(90)).toBe("1 hour 30 minutes");
    expect(formatShift(120)).toBe("2 hours");
  });
});
