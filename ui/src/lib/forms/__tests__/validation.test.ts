import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import {
  LEAD_TIME_PATTERN,
  leadTimeApplies,
  parseRetries,
  resolveLeadTime,
  validateScheduleWindow,
} from "@/lib/forms/validation";

describe("validateScheduleWindow", () => {
  const window = (start: string, end: string, days = ["MON"] as const) => ({
    start,
    end,
    daysOfWeek: [...days],
  });

  it("accepts HH:MM and H:MM times the webhook accepts", () => {
    expect(validateScheduleWindow(window("20:00", "06:00"), "Window #1")).toBeUndefined();
    expect(validateScheduleWindow(window("8:05", "23:59"), "Window #1")).toBeUndefined();
  });

  it("requires both start and end", () => {
    expect(validateScheduleWindow(window(" ", "06:00"), "Window #1")).toBe(
      "Window #1 requires both start and end times (HH:MM).",
    );
  });

  it("rejects times outside the webhook's HH:MM pattern", () => {
    expect(validateScheduleWindow(window("24:00", "06:00"), "Window #2")).toBe(
      'Window #2 start "24:00" must be in HH:MM format (e.g. 20:00).',
    );
    expect(validateScheduleWindow(window("20:00", "6:5"), "Window #2")).toBe(
      'Window #2 end "6:5" must be in HH:MM format (e.g. 06:00).',
    );
    expect(validateScheduleWindow(window("20:00:00", "06:00"), "Window #2")).toMatch(/HH:MM/);
  });

  it("rejects a window whose start equals its end", () => {
    expect(validateScheduleWindow(window("08:00", "08:00"), "Window #1")).toBe(
      "Window #1 start and end times must be different.",
    );
  });

  it("compares start and end as strings, exactly like the webhook", () => {
    expect(validateScheduleWindow(window("8:00", "08:00"), "Window #1")).toBeUndefined();
  });

  it("requires at least one day", () => {
    expect(validateScheduleWindow({ start: "20:00", end: "06:00", daysOfWeek: [] }, "Window #1")).toBe(
      "Window #1 requires at least one day of the week.",
    );
  });
});

describe("parseRetries", () => {
  it("leaves retries unset when the field is blank", () => {
    expect(parseRetries("  ")).toEqual({});
  });

  it("accepts the CRD range 0 to 10", () => {
    expect(parseRetries("0")).toEqual({ value: 0 });
    expect(parseRetries("10")).toEqual({ value: 10 });
  });

  it("rejects values outside the CRD range or non-integers", () => {
    const error = "Retries must be an integer between 0 and 10.";
    expect(parseRetries("11")).toEqual({ error });
    expect(parseRetries("-1")).toEqual({ error });
    expect(parseRetries("1.5")).toEqual({ error });
    expect(parseRetries("abc")).toEqual({ error });
  });
});

describe("leadTime rules", () => {
  it("uses the CRD's leadTime pattern exactly", () => {
    const types = readFileSync(
      path.resolve(__dirname, "../../../../../api/v1alpha1/scheduleexception_types.go"),
      "utf8",
    );
    const marker = /Pattern=`([^`]+)`\s*\n\s*LeadTime string/.exec(types);
    expect(marker?.[1]).toBe(LEAD_TIME_PATTERN.source);
  });

  it("applies to awake and deprecated suspend exceptions only", () => {
    expect(leadTimeApplies("awake")).toBe(true);
    expect(leadTimeApplies("suspend")).toBe(true);
    expect(leadTimeApplies("replace")).toBe(false);
  });

  it("omits leadTime for types the webhook rejects it on", () => {
    expect(resolveLeadTime("replace", "not-a-duration")).toEqual({});
  });

  it("omits a blank leadTime", () => {
    expect(resolveLeadTime("awake", "  ")).toEqual({});
    expect(resolveLeadTime("suspend", "  ")).toEqual({});
  });

  it("accepts durations matching the CRD pattern", () => {
    expect(resolveLeadTime("awake", " 30m ")).toEqual({ value: "30m" });
    expect(resolveLeadTime("suspend", " 30m ")).toEqual({ value: "30m" });
    expect(resolveLeadTime("awake", "1h30m")).toEqual({ value: "1h30m" });
    expect(resolveLeadTime("awake", "1.5h")).toEqual({ value: "1.5h" });
  });

  it("rejects durations the CRD pattern rejects", () => {
    const error = "Lead time must be a duration such as 30m, 1h or 90s.";
    expect(resolveLeadTime("awake", "30")).toEqual({ error });
    expect(resolveLeadTime("awake", "-1h")).toEqual({ error });
    expect(resolveLeadTime("awake", "1 h")).toEqual({ error });
  });
});
