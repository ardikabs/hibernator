import { describe, expect, it } from "vitest";
import type { HibernatePlan, ScheduleException } from "@/lib/api/types";
import {
  deleteConfirmationMatches,
  describeExceptionDeletion,
  describePlanDeletion,
} from "@/lib/views/delete-confirmation";

const plan = (phase: string) =>
  ({ metadata: { name: "nightly", namespace: "team-a" }, spec: {}, status: { phase } }) as unknown as HibernatePlan;

const exception = (state: string) =>
  ({
    metadata: { name: "release-week", namespace: "team-a" },
    spec: { planRef: { name: "nightly" } },
    status: { state },
  }) as unknown as ScheduleException;

describe("deleteConfirmationMatches", () => {
  it("needs the exact name, forgiving surrounding spaces", () => {
    expect(deleteConfirmationMatches("nightly", "nightly")).toBe(true);
    expect(deleteConfirmationMatches("  nightly ", "nightly")).toBe(true);
    expect(deleteConfirmationMatches("Nightly", "nightly")).toBe(false);
    expect(deleteConfirmationMatches("night", "nightly")).toBe(false);
    expect(deleteConfirmationMatches("", "nightly")).toBe(false);
  });
});

describe("describePlanDeletion", () => {
  it("warns that hibernated targets stay hibernated", () => {
    const text = describePlanDeletion(plan("Hibernated")).join(" ");
    expect(text).toMatch(/stay hibernated/);
    expect(text).not.toMatch(/jobs/);
  });

  it("warns that running jobs are stopped while an operation runs", () => {
    expect(describePlanDeletion(plan("Hibernating")).join(" ")).toMatch(/jobs still in progress are stopped/);
  });

  it("keeps an awake plan to the schedule and restore data lines", () => {
    const lines = describePlanDeletion(plan("Active"));
    expect(lines).toHaveLength(2);
    expect(lines[1]).toContain("hibernator-restore-nightly");
  });
});

describe("describeExceptionDeletion", () => {
  it("says an active exception's plan returns to its schedule now", () => {
    expect(describeExceptionDeletion(exception("Active"))[0]).toMatch(/in effect now.*nightly goes back/);
  });

  it("says a finished exception only loses its record", () => {
    expect(describeExceptionDeletion(exception("Expired"))[0]).toMatch(/only removes the record/);
    expect(describeExceptionDeletion(exception("Detached"))[0]).toMatch(/only removes the record/);
  });

  it("says a pending exception never takes effect", () => {
    expect(describeExceptionDeletion(exception("Pending"))[0]).toMatch(/hasn't started yet/);
  });
});
