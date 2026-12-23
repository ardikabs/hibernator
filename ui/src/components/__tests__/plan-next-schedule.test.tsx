import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { PlanNextSchedule } from "@/components/plan-next-schedule";
import type { HibernatePlan } from "@/lib/api/types";

(globalThis as unknown as { React: typeof React }).React = React;

function makePlan(overrides: Partial<HibernatePlan> = {}): HibernatePlan {
  return {
    metadata: {
      namespace: "dev-team",
      name: "dev-cluster",
    },
    spec: {
      schedule: {
        timezone: "UTC",
        offHours: [{ start: "20:00", end: "06:00", daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI"] }],
      },
      execution: {
        strategy: { type: "Sequential" },
      },
      targets: [],
    },
    status: {
      phase: "Active",
    },
    ownership: {
      source: "hibernator",
      editable: true,
      reason: "Managed by Hibernator UI",
    },
    readiness: {
      status: "Ready",
      summary: "All targets ready",
    },
    ...overrides,
  };
}

describe("PlanNextSchedule", () => {
  it("renders the next scheduled transition and pre-filtered shortcuts to Timeline and Upcoming", () => {
    const html = renderToStaticMarkup(
      <PlanNextSchedule
        plan={makePlan({
          nextEvent: {
            operation: "Hibernate",
            time: "2026-11-30T20:00:00Z",
            inSeconds: 7200,
            cause: "base schedule",
          },
        })}
      />,
    );

    expect(html).toContain("Next scheduled transition");
    expect(html).toContain("Hibernate");
    expect(html).toContain("in 2h");
    expect(html).toContain("base schedule");
    expect(html).toContain('href="/timeline?namespace=dev-team&amp;plan=dev-cluster"');
    expect(html).toContain('href="/upcoming?namespace=dev-team&amp;plan=dev-cluster"');
  });

  it("highlights exception-driven transitions and manual override warnings", () => {
    const html = renderToStaticMarkup(
      <PlanNextSchedule
        plan={makePlan({
          controls: {
            suspended: false,
            suspendedInSpec: false,
            override: {
              target: "wakeup",
            },
          },
          nextEvent: {
            operation: "WakeUp",
            time: "2026-11-30T21:00:00Z",
            inSeconds: 3600,
            cause: "suspend exception late-release",
            exceptionName: "late-release",
          },
        })}
      />,
    );

    expect(html).toContain("Wake Up");
    expect(html).toContain("Exception: late-release");
    expect(html).toContain("Manual override (wake up) is active");
  });

  it("explains annotation suspension while keeping shortcuts available", () => {
    const html = renderToStaticMarkup(
      <PlanNextSchedule
        plan={makePlan({
          controls: {
            suspended: true,
            suspendedInSpec: false,
            suspendUntil: "2026-12-01T12:00:00Z",
          },
        })}
      />,
    );

    expect(html).toContain("Schedule suspended");
    expect(html).toContain("Resumes");
    expect(html).toContain('href="/timeline?namespace=dev-team&amp;plan=dev-cluster"');
    expect(html).toContain('href="/upcoming?namespace=dev-team&amp;plan=dev-cluster"');
  });

  it("explains when no off-hours windows are configured", () => {
    const html = renderToStaticMarkup(
      <PlanNextSchedule
        plan={makePlan({
          spec: {
            schedule: { timezone: "UTC", offHours: [] },
            execution: { strategy: { type: "Sequential" } },
            targets: [],
          },
        })}
      />,
    );

    expect(html).toContain("No off-hours windows configured");
  });
});
