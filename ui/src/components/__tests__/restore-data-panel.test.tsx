import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

// Next.js uses automatic JSX runtime while Vitest's esbuild transform defaults to classic React.createElement.
(globalThis as unknown as { React: typeof React }).React = React;
import { RestoreDataView } from "@/components/restore-data-panel";
import type { PlanRestoreResponse } from "@/lib/api/types";

const plan = { namespace: "team-a", name: "app" };

const data: PlanRestoreResponse = {
  namespace: "team-a",
  plan: "app",
  targets: [
    {
      target: "db",
      executor: "rds",
      inPlan: true,
      isLive: true,
      restored: false,
      version: 2,
      cycleId: "cyc-7",
      capturedAt: "2026-12-01T20:05:00Z",
      resources: [
        {
          id: "instance:prod-db",
          state: { wasRunning: true, instanceClass: "db.r6g.large" },
          staleCount: 1,
          excluded: true,
          lastReportedAt: "2026-12-01T20:04:00Z",
        },
      ],
    },
    {
      target: "legacy",
      executor: "ec2",
      inPlan: false,
      isLive: false,
      restored: false,
      version: 1,
      resources: [],
    },
  ],
};

function render(props: Partial<React.ComponentProps<typeof RestoreDataView>>) {
  return renderToStaticMarkup(
    <RestoreDataView plan={plan} planTimezone="UTC" loading={false} data={null} error={null} {...props} />,
  );
}

describe("RestoreDataView", () => {
  it("shows the empty state when nothing has been saved", () => {
    const html = render({ data: { namespace: "team-a", plan: "app", targets: [] } });
    expect(html).toContain("No restore data yet. It is saved when the plan hibernates.");
  });

  it("shows access denied with the permission it needs", () => {
    const html = render({ error: { status: 403, code: "forbidden", message: "insufficient permissions" }, onRetry: () => {} });
    expect(html).toContain("Access denied");
    expect(html).toContain("restore get on team-a/app");
    expect(html).not.toContain("Retry");
  });

  it("offers a retry for other load failures", () => {
    const html = render({ error: { status: 500, code: "get_failed", message: "boom" }, onRetry: () => {} });
    expect(html).toContain("Unable to load restore data");
    expect(html).toContain("boom");
    expect(html).toContain("Retry");
  });

  it("shows a loading state before the first response", () => {
    expect(render({ loading: true })).toContain("Loading restore data");
  });

  it("summarizes each target and keeps resources collapsed until expanded", () => {
    const html = render({ data });
    expect(html).toContain("db");
    expect(html).toContain("rds");
    expect(html).toContain("Live");
    expect(html).toContain("cyc-7");
    expect(html).toContain("Not live");
    expect(html).toContain("Not in plan");
    expect(html).toContain('aria-expanded="false"');
    expect(html).not.toContain("instance:prod-db");
  });

  it("lists resources with key fields, flags and the full JSON for an expanded target", () => {
    const html = render({ data, initiallyExpanded: ["db"] });
    expect(html).toContain('aria-expanded="true"');
    expect(html).toContain("instance:prod-db");
    expect(html).toContain("instanceClass");
    expect(html).toContain("db.r6g.large");
    expect(html).toContain("Excluded");
    expect(html).toContain("Stale");
    expect(html).toContain("<details");
    expect(html).toContain("Copy JSON");
    expect(html).toContain("&quot;instanceClass&quot;: &quot;db.r6g.large&quot;");
  });

  it("links to the explorer, and each resource to its place in it", () => {
    const html = render({ data, initiallyExpanded: ["db"] });
    expect(html).toContain('href="/plans/team-a/app/restore"');
    expect(html).toContain("Open explorer");
    expect(html).toContain('href="/plans/team-a/app/restore?target=db&amp;resource=instance%3Aprod-db"');
  });

  it("keeps the last data on screen when a refresh fails", () => {
    const html = render({ data, refreshError: { status: 500, code: "x", message: "timeout" } });
    expect(html).toContain("Refresh failed");
    expect(html).toContain("db");
  });
});
