import { describe, expect, it } from "vitest";
import type { ScheduleException } from "@/lib/api/types";
import {
  EXCEPTION_REASON_ANNOTATION,
  EXCEPTION_REFERENCE_ANNOTATION,
} from "@/lib/forms/exception-name";
import {
  DEFAULT_EXCEPTION_FILTERS,
  filterExceptions,
  getExceptionReason,
  getExceptionReference,
  isSafeHttpUrl,
} from "@/lib/views/exceptions";

function makeException(
  name: string,
  annotations?: Record<string, string>,
): ScheduleException {
  return {
    metadata: {
      name,
      namespace: "team-a",
      annotations,
    },
    spec: {
      planRef: { name: "staging-app", namespace: "team-a" },
      type: "awake",
      validFrom: "2026-12-01T00:00:00Z",
      validUntil: "2026-12-02T00:00:00Z",
      windows: [{ start: "00:00", end: "23:59", daysOfWeek: ["MON"] }],
    },
    status: { state: "Active" },
    ownership: { source: "hibernator", editable: true, reason: "UI" },
    expiringSoon: false,
    stale: false,
  };
}

describe("exceptions view reason & reference helpers", () => {
  it("extracts trimmed reason and reference annotations", () => {
    const exc = makeException("exception-20261225-ab12", {
      [EXCEPTION_REASON_ANNOTATION]: "  Ramadan support  ",
      [EXCEPTION_REFERENCE_ANNOTATION]: "  https://slack.example/archives/C1/p999 ",
    });
    expect(getExceptionReason(exc)).toBe("Ramadan support");
    expect(getExceptionReference(exc)).toBe("https://slack.example/archives/C1/p999");

    const plain = makeException("exception-20261225-cd34");
    expect(getExceptionReason(plain)).toBe("");
    expect(getExceptionReference(plain)).toBe("");
  });

  it("accepts only safe http/https URLs", () => {
    expect(isSafeHttpUrl("https://workspace.slack.com/archives/C01/p123456")).toBe(true);
    expect(isSafeHttpUrl("http://tickets.internal/INC-42")).toBe(true);
    expect(isSafeHttpUrl("  https://example.com/path?a=1  ")).toBe(true);
    expect(isSafeHttpUrl("https://slack.com/p123 approved by Bob")).toBe(false);
    expect(isSafeHttpUrl("https://example.com/a\tb")).toBe(false);
    expect(isSafeHttpUrl("https://example.com/a\nb")).toBe(false);
    expect(isSafeHttpUrl("Email: Q4 Release Freeze Approval")).toBe(false);
    expect(isSafeHttpUrl("javascript:alert(1)")).toBe(false);
    expect(isSafeHttpUrl("data:text/html,hello")).toBe(false);
    expect(isSafeHttpUrl("ftp://files.example.com/doc")).toBe(false);
    expect(isSafeHttpUrl("")).toBe(false);
  });

  it("filters exceptions by reason and reference annotations", () => {
    const items = [
      makeException("exc-1", {
        [EXCEPTION_REASON_ANNOTATION]: "Release freeze",
        [EXCEPTION_REFERENCE_ANNOTATION]: "Email: Q4 Freeze Signoff",
      }),
      makeException("exc-2", {
        [EXCEPTION_REASON_ANNOTATION]: "Database migration",
        [EXCEPTION_REFERENCE_ANNOTATION]: "https://slack.example/archives/C42/p111",
      }),
    ];

    expect(
      filterExceptions(items, { ...DEFAULT_EXCEPTION_FILTERS, search: "FREEZE" }).map(
        (e) => e.metadata.name,
      ),
    ).toEqual(["exc-1"]);

    expect(
      filterExceptions(items, { ...DEFAULT_EXCEPTION_FILTERS, search: "signoff" }).map(
        (e) => e.metadata.name,
      ),
    ).toEqual(["exc-1"]);

    expect(
      filterExceptions(items, { ...DEFAULT_EXCEPTION_FILTERS, search: "archives/c42" }).map(
        (e) => e.metadata.name,
      ),
    ).toEqual(["exc-2"]);
  });
});
