import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { GanttTimeline } from "@/components/gantt-timeline";

// Vitest runs without the Next.js automatic JSX runtime plugin, so classic React.createElement
// calls inside shared TSX components expect React on globalThis.
(globalThis as unknown as { React: typeof React }).React = React;
import {
  TimezoneTimestamp,
  formatDualTimestamp,
  formatRelativeCountdown,
} from "@/components/timezone-timestamp";
import type {
  ScheduleException,
  StatusBoardItem,
  TimelinePlanRow,
  TimelineSegment,
} from "@/lib/api/types";
import {
  DEFAULT_EXCEPTION_FILTERS,
  analyzeExceptions,
  filterExceptions,
} from "@/lib/views/exceptions";
import {
  DEFAULT_STATUS_BOARD_FILTERS,
  computeFleetSummary,
  extractStatusBoardFacets,
  filterStatusBoardItems,
  groupStatusBoardItems,
} from "@/lib/views/status-board";
import {
  buildTimelineTicks,
  computeNowMarkerPercent,
  computeTimelineBounds,
  findCurrentOrNextSegment,
  projectTimelineSegments,
} from "@/lib/views/timeline";

function makeStatusBoardItem(overrides: Partial<StatusBoardItem> = {}): StatusBoardItem {
  return {
    namespace: "dev-team",
    name: "dev-cluster",
    labels: {
      team: "platform",
      env: "dev",
    },
    timezone: "Asia/Jakarta",
    phase: "Active",
    availableNow: true,
    cause: "Within active business hours",
    suspend: false,
    targets: [
      {
        name: "eks-workers",
        executor: "eks",
        connector: { kind: "CloudProvider", name: "aws-dev" },
        state: "Completed",
      },
      {
        name: "rds-primary",
        executor: "rds",
        connector: { kind: "CloudProvider", name: "aws-dev" },
        state: "Completed",
      },
    ],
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

function makeException(overrides: Partial<ScheduleException> = {}): ScheduleException {
  return {
    metadata: {
      namespace: "dev-team",
      name: "release-window",
    },
    spec: {
      planRef: { name: "dev-cluster", namespace: "dev-team" },
      validFrom: "2026-12-01T00:00:00Z",
      validUntil: "2026-12-02T00:00:00Z",
      type: "suspend",
      windows: [{ start: "18:00", end: "23:00", daysOfWeek: ["MON", "TUE"] }],
    },
    status: {
      state: "Active",
    },
    ownership: {
      source: "hibernator",
      editable: true,
      reason: "Managed by Hibernator UI",
    },
    expiringSoon: false,
    stale: false,
    ...overrides,
  };
}

describe("Status board filtering and grouping (F1)", () => {
  const items: StatusBoardItem[] = [
    makeStatusBoardItem({
      namespace: "dev-team",
      name: "dev-alpha",
      labels: { team: "platform", env: "dev" },
      phase: "Active",
      availableNow: true,
      targets: [
        {
          name: "eks-dev",
          executor: "eks",
          connector: { kind: "CloudProvider", name: "aws-dev" },
        },
      ],
    }),
    makeStatusBoardItem({
      namespace: "staging-team",
      name: "staging-payments",
      labels: { "hibernator.ardikabs.com/team": "payments", env: "staging" },
      phase: "Hibernated",
      availableNow: false,
      cause: "Off-hours hibernation window",
      targets: [
        {
          name: "karpenter-pool",
          executor: "karpenter",
          connector: { kind: "K8SCluster", name: "eks-staging" },
        },
      ],
    }),
    makeStatusBoardItem({
      namespace: "qa-team",
      name: "qa-sandbox",
      labels: {},
      phase: "Error",
      availableNow: false,
      cause: "RDS snapshot failed",
      targets: [
        {
          name: "db-qa",
          executor: "rds",
          connector: { kind: "CloudProvider", name: "aws-qa" },
        },
      ],
    }),
  ];

  it("filters by availableNow, namespace, team, connector, executor, phase, and search", () => {
    expect(
      filterStatusBoardItems(items, { ...DEFAULT_STATUS_BOARD_FILTERS, availableNowOnly: true }),
    ).toHaveLength(1);

    expect(
      filterStatusBoardItems(items, { ...DEFAULT_STATUS_BOARD_FILTERS, namespace: "staging-team" }).map(
        (i) => i.name,
      ),
    ).toEqual(["staging-payments"]);

    expect(
      filterStatusBoardItems(items, { ...DEFAULT_STATUS_BOARD_FILTERS, team: "payments" }).map(
        (i) => i.name,
      ),
    ).toEqual(["staging-payments"]);

    expect(
      filterStatusBoardItems(items, { ...DEFAULT_STATUS_BOARD_FILTERS, connector: "eks-staging" }).map(
        (i) => i.name,
      ),
    ).toEqual(["staging-payments"]);

    expect(
      filterStatusBoardItems(items, { ...DEFAULT_STATUS_BOARD_FILTERS, executor: "rds" }).map(
        (i) => i.name,
      ),
    ).toEqual(["qa-sandbox"]);

    expect(
      filterStatusBoardItems(items, { ...DEFAULT_STATUS_BOARD_FILTERS, phase: "Error" }).map(
        (i) => i.name,
      ),
    ).toEqual(["qa-sandbox"]);

    expect(
      filterStatusBoardItems(items, { ...DEFAULT_STATUS_BOARD_FILTERS, search: "snapshot" }).map(
        (i) => i.name,
      ),
    ).toEqual(["qa-sandbox"]);
  });

  it("extracts facets, groups items cleanly, and computes fleet summary", () => {
    const facets = extractStatusBoardFacets(items);
    expect(facets.namespaces).toEqual(["dev-team", "qa-team", "staging-team"]);
    expect(facets.teams).toEqual(["payments", "platform"]);
    expect(facets.connectors).toEqual(["aws-dev", "aws-qa", "eks-staging"]);
    expect(facets.executors).toEqual(["eks", "karpenter", "rds"]);

    const byTeam = groupStatusBoardItems(items, "team");
    expect(byTeam.map((g) => g.key)).toEqual(["payments", "platform", "Unassigned"]);

    const summary = computeFleetSummary(items);
    expect(summary).toMatchObject({
      total: 3,
      availableNow: 1,
      active: 1,
      hibernated: 1,
      error: 1,
    });
  });
});

describe("Gantt timeline projection, clamping, and SSR rendering (F2)", () => {
  const from = "2026-12-01T00:00:00.000Z";
  const to = "2026-12-02T00:00:00.000Z";

  it("computes bounds for today, 7d, and 30d ranges", () => {
    const ref = new Date("2026-12-01T10:30:00.000Z");
    const today = computeTimelineBounds("today", ref);
    expect(today.from).toBe("2026-12-01T00:00:00.000Z");
    expect(today.to).toBe("2026-12-02T00:00:00.000Z");

    const week = computeTimelineBounds("7d", ref);
    expect(week.to).toBe("2026-12-08T00:00:00.000Z");

    const month = computeTimelineBounds("30d", ref);
    expect(month.to).toBe("2026-12-31T00:00:00.000Z");
  });

  it("projects and clamps segments to [from, to] and drops out-of-range segments", () => {
    const segments: TimelineSegment[] = [
      // Completely before window
      {
        start: "2026-11-30T00:00:00Z",
        end: "2026-11-30T23:00:00Z",
        effectiveState: "Hibernated",
        layer: "base",
        cause: "Previous day",
      },
      // Starts before window, ends 6 hours in (25%)
      {
        start: "2026-11-30T20:00:00Z",
        end: "2026-12-01T06:00:00Z",
        effectiveState: "Hibernated",
        layer: "base",
        cause: "Overnight base off-hours",
      },
      // Inside window: 06:00 to 18:00 (25% -> 75%, width 50%)
      {
        start: "2026-12-01T06:00:00Z",
        end: "2026-12-01T18:00:00Z",
        effectiveState: "Active",
        layer: "active",
        cause: "Business hours",
      },
      // Overlaps end: 18:00 to next day 04:00 (clamped to 75% -> 100%, width 25%)
      {
        start: "2026-12-01T18:00:00Z",
        end: "2026-12-02T04:00:00Z",
        effectiveState: "Active",
        layer: "suspend",
        cause: "Release freeze override",
        exceptionName: "release-freeze",
      },
    ];

    const projected = projectTimelineSegments(segments, from, to);
    expect(projected).toHaveLength(3);
    expect(projected[0]).toMatchObject({ leftPercent: 0, widthPercent: 25 });
    expect(projected[1]).toMatchObject({ leftPercent: 25, widthPercent: 50 });
    expect(projected[2]).toMatchObject({ leftPercent: 75, widthPercent: 25 });

    const current = findCurrentOrNextSegment(segments, new Date("2026-12-01T19:00:00Z"));
    expect(current?.exceptionName).toBe("release-freeze");
  });

  it("computes Now marker percent inside bounds and null outside bounds", () => {
    expect(computeNowMarkerPercent(from, to, new Date("2026-12-01T12:00:00Z"))).toBe(50);
    expect(computeNowMarkerPercent(from, to, new Date("2026-11-30T12:00:00Z"))).toBeNull();
    expect(computeNowMarkerPercent(from, to, new Date("2026-12-03T12:00:00Z"))).toBeNull();

    const ticks = buildTimelineTicks(from, to, "today");
    expect(ticks).toHaveLength(5);
    expect(ticks[0]?.percent).toBe(0);
    expect(ticks[4]?.percent).toBe(100);
  });

  it("renders GanttTimeline SSR markup with layers, Now line, and targets", () => {
    const plans: TimelinePlanRow[] = [
      {
        namespace: "dev-team",
        name: "dev-cluster",
        timezone: "Asia/Jakarta",
        phase: "Active",
        suspend: false,
        segments: [
          {
            start: "2026-12-01T00:00:00Z",
            end: "2026-12-01T12:00:00Z",
            effectiveState: "Hibernated",
            layer: "base",
            cause: "Off-hours",
          },
          {
            start: "2026-12-01T12:00:00Z",
            end: "2026-12-02T00:00:00Z",
            effectiveState: "Active",
            layer: "suspend",
            cause: "Demo override",
            exceptionName: "demo-day",
          },
        ],
        targets: [
          { name: "eks-nodes", executor: "eks" },
          { name: "rds-db", executor: "rds" },
        ],
      },
    ];

    const html = renderToStaticMarkup(
      <GanttTimeline
        from={from}
        to={to}
        plans={plans}
        range="today"
        now={new Date("2026-12-01T06:00:00Z")}
      />,
    );

    expect(html).toContain("dev-cluster");
    expect(html).toContain("/plans/dev-team/dev-cluster");
    expect(html).toContain("gantt__segment--base");
    expect(html).toContain("gantt__segment--suspend");
    expect(html).toContain("gantt__now-line");
    expect(html).toContain('data-now-percent="25"');
    expect(html).toContain("2 targets");
    expect(html).toContain("demo-day");
  });
});

describe("Dual-timezone timestamp formatting and rendering", () => {
  const iso = "2026-12-01T13:00:00Z";

  it("formats dual timezones and relative countdowns", () => {
    const dual = formatDualTimestamp(iso, "Asia/Jakarta", "America/New_York");
    expect(dual.sameZone).toBe(false);
    expect(dual.planText).toContain("20:00");
    expect(dual.viewerText).toContain("08:00");

    const same = formatDualTimestamp(iso, "UTC", "UTC");
    expect(same.sameZone).toBe(true);

    expect(formatRelativeCountdown(0)).toBe("now");
    expect(formatRelativeCountdown(-10)).toBe("now");
    expect(formatRelativeCountdown(45)).toBe("in 45s");
    expect(formatRelativeCountdown(300)).toBe("in 5m");
    expect(formatRelativeCountdown(5400)).toBe("in 1h 30m");
    expect(formatRelativeCountdown(90000)).toBe("in 1d 1h");
  });

  it("renders both, plan-only, viewer-only, and empty modes", () => {
    const bothHtml = renderToStaticMarkup(
      <TimezoneTimestamp
        iso={iso}
        planTimezone="Asia/Jakarta"
        viewerTimezone="America/New_York"
        mode="both"
      />,
    );
    expect(bothHtml).toContain("20:00");
    expect(bothHtml).toContain("Local:");
    expect(bothHtml).toContain("08:00");

    const planOnlyHtml = renderToStaticMarkup(
      <TimezoneTimestamp
        iso={iso}
        planTimezone="Asia/Jakarta"
        viewerTimezone="America/New_York"
        mode="plan"
      />,
    );
    expect(planOnlyHtml).toContain("20:00");
    expect(planOnlyHtml).not.toContain("Local:");

    const viewerOnlyHtml = renderToStaticMarkup(
      <TimezoneTimestamp
        iso={iso}
        planTimezone="Asia/Jakarta"
        viewerTimezone="America/New_York"
        mode="viewer"
      />,
    );
    expect(viewerOnlyHtml).toContain("08:00");
    expect(viewerOnlyHtml).not.toContain("20:00");

    const missingHtml = renderToStaticMarkup(<TimezoneTimestamp planTimezone="UTC" />);
    expect(missingHtml).toContain("Not recorded");
  });
});

describe("Exception overview highlights and filtering (F6)", () => {
  const exceptions: ScheduleException[] = [
    makeException({
      metadata: { namespace: "dev-team", name: "exc-1" },
      spec: {
        planRef: { name: "hot-plan", namespace: "dev-team" },
        validFrom: "2026-12-01T00:00:00Z",
        validUntil: "2026-12-01T12:00:00Z",
        type: "suspend",
        windows: [{ start: "00:00", end: "12:00", daysOfWeek: ["TUE"] }],
      },
      status: { state: "Active" },
      expiringSoon: true,
      stale: false,
    }),
    makeException({
      metadata: { namespace: "dev-team", name: "exc-2" },
      spec: {
        planRef: { name: "hot-plan", namespace: "dev-team" },
        validFrom: "2026-11-20T00:00:00Z",
        validUntil: "2026-11-21T00:00:00Z",
        type: "extend",
        windows: [{ start: "20:00", end: "23:00", daysOfWeek: ["FRI"] }],
      },
      status: { state: "Expired" },
      expiringSoon: false,
      stale: true,
    }),
    makeException({
      metadata: { namespace: "dev-team", name: "exc-3" },
      spec: {
        planRef: { name: "hot-plan", namespace: "dev-team" },
        validFrom: "2026-12-05T00:00:00Z",
        validUntil: "2026-12-06T00:00:00Z",
        type: "replace",
        windows: [{ start: "19:00", end: "07:00", daysOfWeek: ["SAT"] }],
      },
      status: { state: "Pending" },
      expiringSoon: false,
      stale: false,
    }),
    makeException({
      metadata: { namespace: "staging-team", name: "exc-other" },
      spec: {
        planRef: { name: "staging-plan", namespace: "staging-team" },
        validFrom: "2026-12-01T00:00:00Z",
        validUntil: "2026-12-10T00:00:00Z",
        type: "suspend",
        windows: [{ start: "18:00", end: "22:00", daysOfWeek: ["MON"] }],
      },
      status: { state: "Active" },
      expiringSoon: false,
      stale: false,
    }),
  ];

  it("highlights expiring soon, stale/expired, and plans with >= 3 exceptions", () => {
    const insights = analyzeExceptions(exceptions);
    expect(insights.total).toBe(4);
    expect(insights.active).toBe(2);
    expect(insights.pending).toBe(1);
    expect(insights.expired).toBe(1);
    expect(insights.expiringSoon.map((e) => e.metadata.name)).toEqual(["exc-1"]);
    expect(insights.stale.map((e) => e.metadata.name)).toEqual(["exc-2"]);
    expect(insights.highCountPlans).toEqual([
      {
        planKey: "dev-team/hot-plan",
        namespace: "dev-team",
        planName: "hot-plan",
        total: 3,
        activeCount: 1,
        exceptionNames: ["exc-1", "exc-2", "exc-3"],
      },
    ]);
  });

  it("filters exceptions by highlight, namespace, state, type, and search", () => {
    expect(
      filterExceptions(exceptions, {
        ...DEFAULT_EXCEPTION_FILTERS,
        highlight: "expiringSoon",
      }).map((e) => e.metadata.name),
    ).toEqual(["exc-1"]);

    expect(
      filterExceptions(exceptions, {
        ...DEFAULT_EXCEPTION_FILTERS,
        highlight: "stale",
      }).map((e) => e.metadata.name),
    ).toEqual(["exc-2"]);

    expect(
      filterExceptions(exceptions, {
        ...DEFAULT_EXCEPTION_FILTERS,
        namespace: "staging-team",
        type: "suspend",
      }).map((e) => e.metadata.name),
    ).toEqual(["exc-other"]);

    expect(
      filterExceptions(exceptions, {
        ...DEFAULT_EXCEPTION_FILTERS,
        state: "Pending",
      }).map((e) => e.metadata.name),
    ).toEqual(["exc-3"]);
  });
});
