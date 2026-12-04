import { describe, expect, it } from "vitest";
import {
  computeNowMarkerPercent,
  percentToInstant,
  pointerPercent,
  resolveHoverLabelZones,
} from "../timeline";

describe("pointerPercent", () => {
  it("maps a pointer position to a percentage of the track", () => {
    expect(pointerPercent(100, 100, 400)).toBe(0);
    expect(pointerPercent(300, 100, 400)).toBe(50);
    expect(pointerPercent(500, 100, 400)).toBe(100);
  });

  it("returns null outside the track or for a track with no width", () => {
    expect(pointerPercent(99, 100, 400)).toBeNull();
    expect(pointerPercent(501, 100, 400)).toBeNull();
    expect(pointerPercent(200, 100, 0)).toBeNull();
    expect(pointerPercent(Number.NaN, 100, 400)).toBeNull();
  });
});

describe("percentToInstant", () => {
  const from = "2026-12-03T00:00:00.000Z";
  const to = "2026-12-10T00:00:00.000Z";

  it("is the inverse of the now marker", () => {
    const now = new Date("2026-12-05T13:37:00.000Z");
    const percent = computeNowMarkerPercent(from, to, now);
    expect(percent).not.toBeNull();
    const back = Date.parse(percentToInstant(from, to, percent as number) as string);
    // The percentage is rounded to four decimals: within a minute over a week.
    expect(Math.abs(back - now.getTime())).toBeLessThan(60_000);
  });

  it("maps the ends of the range", () => {
    expect(percentToInstant(from, to, 0)).toBe(from);
    expect(percentToInstant(from, to, 100)).toBe(to);
    expect(percentToInstant(from, to, 150)).toBe(to);
  });

  it("returns null for a broken range", () => {
    expect(percentToInstant("nope", to, 10)).toBeNull();
    expect(percentToInstant(to, from, 10)).toBeNull();
  });
});

describe("resolveHoverLabelZones", () => {
  it("uses the viewer's zone for Local", () => {
    expect(resolveHoverLabelZones("viewer", "Asia/Jakarta", ["Europe/Berlin"])).toEqual({
      primary: "Asia/Jakarta",
      mixedPlanZones: false,
    });
  });

  it("uses the plans' zone for Plan when every visible plan shares it", () => {
    expect(resolveHoverLabelZones("plan", "Asia/Jakarta", ["Europe/Berlin", "Europe/Berlin"])).toEqual({
      primary: "Europe/Berlin",
      mixedPlanZones: false,
    });
  });

  it("shows the plans' zone and the viewer's for Both", () => {
    expect(resolveHoverLabelZones("both", "Asia/Jakarta", ["Europe/Berlin"])).toEqual({
      primary: "Europe/Berlin",
      secondary: "Asia/Jakarta",
      mixedPlanZones: false,
    });
    expect(resolveHoverLabelZones("both", "Europe/Berlin", ["Europe/Berlin"])).toEqual({
      primary: "Europe/Berlin",
      mixedPlanZones: false,
    });
  });

  it("falls back to the viewer's zone, and says so, when plans run on different zones", () => {
    expect(resolveHoverLabelZones("plan", "Asia/Jakarta", ["Europe/Berlin", "UTC"])).toEqual({
      primary: "Asia/Jakarta",
      mixedPlanZones: true,
    });
    expect(resolveHoverLabelZones("both", "Asia/Jakarta", [])).toEqual({ primary: "Asia/Jakarta", mixedPlanZones: false });
  });
});
