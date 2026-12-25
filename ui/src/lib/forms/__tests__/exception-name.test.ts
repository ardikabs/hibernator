import { describe, expect, it } from "vitest";
import {
  buildExceptionAnnotations,
  EXCEPTION_NAME_PATTERN,
  EXCEPTION_REASON_ANNOTATION,
  EXCEPTION_REFERENCE_ANNOTATION,
  generateExceptionName,
  generateUniqueExceptionNames,
} from "@/lib/forms/exception-name";

describe("exception-name utilities", () => {
  it("generates names matching exception-YYYYMMDD-xxxx using the UTC date", () => {
    const date = new Date("2026-12-25T23:45:00Z");
    const name = generateExceptionName(date);
    expect(name).toMatch(EXCEPTION_NAME_PATTERN);
    expect(name.startsWith("exception-20261225-")).toBe(true);
  });

  it("generates distinct names in a batch and avoids excluded names", () => {
    const date = new Date("2026-11-30T10:00:00Z");
    const excluded = ["exception-20261130-aaaa", "exception-20261130-bbbb"];
    const batch = generateUniqueExceptionNames(25, date, excluded);

    expect(batch).toHaveLength(25);
    expect(new Set(batch).size).toBe(25);
    for (const item of batch) {
      expect(item).toMatch(EXCEPTION_NAME_PATTERN);
      expect(item.startsWith("exception-20261130-")).toBe(true);
      expect(excluded).not.toContain(item);
    }

    expect(generateUniqueExceptionNames(0, date)).toEqual([]);
  });

  it("merges reason and reference annotations while preserving unrelated annotations", () => {
    const existing = {
      "custom.example.com/owner": "platform-sre",
      [EXCEPTION_REASON_ANNOTATION]: "Old reason",
      [EXCEPTION_REFERENCE_ANNOTATION]: "Old ref",
    };

    const updated = buildExceptionAnnotations(
      existing,
      "  Release freeze  ",
      " https://workspace.slack.com/archives/C1/p123 ",
    );
    expect(updated).toEqual({
      "custom.example.com/owner": "platform-sre",
      [EXCEPTION_REASON_ANNOTATION]: "Release freeze",
      [EXCEPTION_REFERENCE_ANNOTATION]: "https://workspace.slack.com/archives/C1/p123",
    });
    // Must not mutate the original map.
    expect(existing[EXCEPTION_REASON_ANNOTATION]).toBe("Old reason");

    // Clearing both reason and reference removes only those two keys.
    const cleared = buildExceptionAnnotations(existing, "   ", "");
    expect(cleared).toEqual({
      "custom.example.com/owner": "platform-sre",
    });
    expect(cleared).not.toHaveProperty(EXCEPTION_REASON_ANNOTATION);
    expect(cleared).not.toHaveProperty(EXCEPTION_REFERENCE_ANNOTATION);

    // Works cleanly with undefined existing map.
    expect(buildExceptionAnnotations(undefined, "Incident", "")).toEqual({
      [EXCEPTION_REASON_ANNOTATION]: "Incident",
    });
    expect(buildExceptionAnnotations(undefined, "", "")).toEqual({});
  });
});
