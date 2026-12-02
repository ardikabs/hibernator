import { describe, expect, it } from "vitest";
import { datetimeLocalToRfc3339, isoToDatetimeLocal } from "@/lib/forms/datetime";

describe("datetimeLocalToRfc3339", () => {
  it("treats a minute-precision datetime-local value as UTC", () => {
    expect(datetimeLocalToRfc3339("2026-12-01T10:00")).toBe("2026-12-01T10:00:00.000Z");
  });

  it("treats a value with non-zero seconds as UTC rather than browser-local time", () => {
    expect(datetimeLocalToRfc3339("2026-12-01T10:00:30")).toBe("2026-12-01T10:00:30.000Z");
  });

  it("keeps fractional seconds and still parses as UTC", () => {
    expect(datetimeLocalToRfc3339("2026-12-01T10:00:30.250")).toBe("2026-12-01T10:00:30.250Z");
  });

  it("normalizes a value that already carries an explicit zone", () => {
    expect(datetimeLocalToRfc3339("2026-12-01T17:00:00+07:00")).toBe("2026-12-01T10:00:00.000Z");
    expect(datetimeLocalToRfc3339("2026-12-01T10:00Z")).toBe("2026-12-01T10:00:00.000Z");
  });

  it("returns an empty string for blank input", () => {
    expect(datetimeLocalToRfc3339("   ")).toBe("");
  });

  it("rejects formats that would need a local-timezone guess", () => {
    expect(datetimeLocalToRfc3339("2026-12-01 10:00")).toBe("");
    expect(datetimeLocalToRfc3339("Dec 1 2026 10:00")).toBe("");
    expect(datetimeLocalToRfc3339("2026-12-01")).toBe("");
  });

  it("rejects calendar dates that Date would silently roll over", () => {
    expect(datetimeLocalToRfc3339("2026-02-31T10:00")).toBe("");
    expect(datetimeLocalToRfc3339("2026-13-01T10:00")).toBe("");
  });

  it("rejects rolled-over dates that carry an explicit zone", () => {
    expect(datetimeLocalToRfc3339("2026-02-31T10:00Z")).toBe("");
    expect(datetimeLocalToRfc3339("2026-02-31T10:00:00+07:00")).toBe("");
    expect(datetimeLocalToRfc3339("2026-02-28T23:30:00-01:00")).toBe("2026-03-01T00:30:00.000Z");
  });

  // Date reads T24:00 as midnight of the next day, which would move the exception
  // a day without the user having typed a different date.
  it("rejects hour 24, which Date would roll over into the next day", () => {
    expect(datetimeLocalToRfc3339("2026-12-01T24:00")).toBe("");
    expect(datetimeLocalToRfc3339("2026-12-01T24:00:00")).toBe("");
    expect(datetimeLocalToRfc3339("2026-12-01T24:00:00Z")).toBe("");
    expect(datetimeLocalToRfc3339("2026-12-01T24:00:00+07:00")).toBe("");
    expect(datetimeLocalToRfc3339("2026-12-01T23:59")).toBe("2026-12-01T23:59:00.000Z");
    expect(datetimeLocalToRfc3339("2026-12-01T00:00")).toBe("2026-12-01T00:00:00.000Z");
  });

  it("accepts only an uppercase Z, as RFC3339 serializers emit", () => {
    expect(datetimeLocalToRfc3339("2026-12-01T10:00z")).toBe("");
  });

  it("round-trips with isoToDatetimeLocal", () => {
    const iso = "2026-12-01T23:45:00.000Z";
    expect(datetimeLocalToRfc3339(isoToDatetimeLocal(iso))).toBe(iso);
  });
});
