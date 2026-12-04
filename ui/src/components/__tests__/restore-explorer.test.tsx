import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

// Next.js uses automatic JSX runtime while Vitest's esbuild transform defaults to classic React.createElement.
(globalThis as unknown as { React: typeof React }).React = React;
import { ResourceDetail } from "@/components/restore-explorer/resource-detail";
import { RestoreTree } from "@/components/restore-explorer/restore-tree";
import { TargetDetail } from "@/components/restore-explorer/target-detail";
import { ExcludedBadge, MissedBadge, RestoreLegend, missedHelp } from "@/components/restore-explorer/badges";
import { RestoreSubtitle } from "@/components/restore-explorer/restore-subtitle";
import type { RestoreResource, RestoreTarget } from "@/lib/api/types";

const api: RestoreResource = {
  id: "default/Deployment/api",
  state: { replicas: 3 },
  staleCount: 2,
  excluded: true,
  lastReportedAt: "2026-12-03T09:10:00Z",
};
const worker: RestoreResource = { id: "default/Deployment/worker", state: { replicas: 1 }, staleCount: 0, excluded: false };

const workloads: RestoreTarget = {
  target: "api-workloads",
  executor: "workloadscaler",
  inPlan: true,
  isLive: false,
  restored: false,
  version: 3,
  cycleId: "demo-cycle-1",
  capturedAt: "2026-12-03T09:10:00Z",
  resources: [api, worker],
};
const reporting: RestoreTarget = {
  target: "reporting-db",
  executor: "rds",
  inPlan: true,
  isLive: true,
  restored: true,
  version: 1,
  resources: [{ id: "db-prod-01", state: {}, staleCount: 0, excluded: false }],
};
const legacy: RestoreTarget = { ...reporting, target: "legacy-batch", inPlan: false, restored: false };

function tree(props: Partial<React.ComponentProps<typeof RestoreTree>> = {}) {
  return renderToStaticMarkup(
    <RestoreTree
      targets={[workloads, reporting, legacy]}
      selection={{}}
      onSelect={() => {}}
      filter="all"
      query=""
      {...props}
    />,
  );
}

describe("RestoreTree", () => {
  it("lists targets and resources with the excluded marker and missed captures", () => {
    const html = tree();
    expect(html).toContain("api-workloads");
    expect(html).toContain("reporting-db");
    expect(html).toContain("default/Deployment/api");
    expect(html).toContain("⊘");
    expect(html).toContain("Missed 2 captures");
    expect(html).toContain("Restored");
  });

  it("groups entries for targets the plan no longer has", () => {
    const html = tree();
    expect(html).toContain("Not in the plan");
    expect(html.indexOf("legacy-batch")).toBeGreaterThan(html.indexOf("Not in the plan"));
  });

  it("marks the selected resource", () => {
    const html = tree({ selection: { target: "api-workloads", resource: "default/Deployment/worker" } });
    expect(html.match(/aria-current="true"/g)).toHaveLength(1);
  });

  it("says when nothing matches", () => {
    expect(tree({ query: "zzz" })).toContain("No resources match.");
  });

  it("narrows to the filter", () => {
    const html = tree({ filter: "excluded" });
    expect(html).toContain("default/Deployment/api");
    expect(html).not.toContain("default/Deployment/worker");
    expect(html).not.toContain("reporting-db");
  });

  it("lets a collapsed target stay collapsed while a filter is active", () => {
    const html = tree({ filter: "excluded", initiallyCollapsed: ["api-workloads"] });
    expect(html).toContain('aria-expanded="false"');
    expect(html).toMatch(/<ul id="restore-tree-api-workloads"[^>]*hidden=""/);
  });

  it("shows a filtered target expanded by default", () => {
    const html = tree({ filter: "excluded" });
    expect(html).toContain('aria-expanded="true"');
    expect(html).not.toMatch(/<ul id="restore-tree-api-workloads"[^>]*hidden/);
  });

  it("keeps the list that aria-controls names in the document when collapsed", () => {
    const html = tree({ initiallyCollapsed: ["api-workloads"] });
    expect(html).toContain('aria-controls="restore-tree-api-workloads"');
    expect(html).toContain('id="restore-tree-api-workloads"');
  });

  it("shows plan targets that have no entry yet", () => {
    const html = tree({ missingTargets: ["batch"] });
    expect(html).toContain("batch");
    expect(html).toContain("No restore data yet; it&#x27;s saved at the next hibernation.");
  });
});

describe("ResourceDetail", () => {
  it("shows the saved state and the badges", () => {
    const html = renderToStaticMarkup(
      <ResourceDetail target={workloads} resource={api} planTimezone="UTC" actions={<button>Do it</button>} />,
    );
    expect(html).toContain("&quot;replicas&quot;: 3");
    expect(html).toContain("Excluded");
    expect(html).toContain("Not live");
    expect(html).toContain("Missed 2 captures");
    expect(html).toContain("Copy JSON");
    expect(html).toContain("Do it");
  });
});

describe("TargetDetail", () => {
  it("shows entry facts and counts", () => {
    const html = renderToStaticMarkup(<TargetDetail target={workloads} planTimezone="UTC" />);
    expect(html).toContain("workloadscaler");
    expect(html).toContain("demo-cycle-1");
    expect(html).toContain("1 excluded");
  });
});

const miss = "The executor didn't report this resource in the last 2 hibernations, so the next wakeup doesn't restore it. It's removed after 3 missed captures.";

describe("missed captures help", () => {
  it("names what the runner does", () => {
    expect(missedHelp(2)).toBe(miss);
    expect(missedHelp(1)).toContain("in the last hibernation, so");
    expect(missedHelp("N")).toContain("in the last N hibernations, so the next wakeup doesn't restore it.");
  });

  it("is the same text on the badge, the tree row and the legend", () => {
    const badge = renderToStaticMarkup(<MissedBadge count={2} />);
    expect(badge).toContain(`title="${miss.replaceAll("'", "&#x27;")}"`);
    expect(tree()).toContain("The executor didn&#x27;t report this resource in the last 2 hibernations");
    expect(renderToStaticMarkup(<RestoreLegend />)).toContain(
      "The executor didn&#x27;t report this resource in the last N hibernations, so the next wakeup doesn&#x27;t restore it. It&#x27;s removed after 3 missed captures.",
    );
  });

  it("drops the old wording", () => {
    const html = renderToStaticMarkup(<RestoreLegend />) + tree();
    expect(html).not.toContain("controller&#x27;s limit");
  });
});

describe("ExcludedBadge", () => {
  it("keeps the icon and the word as separate flex items so the tag gap applies", () => {
    const html = renderToStaticMarkup(<ExcludedBadge />);
    expect(html).toContain('<span aria-hidden="true">⊘</span>Excluded');
  });
});

describe("target state badges", () => {
  it.each([true, false])("shows Restored without Live or Not live (isLive=%s)", (isLive) => {
    const html = renderToStaticMarkup(<TargetDetail target={{ ...reporting, isLive }} planTimezone="UTC" />);
    expect(html).toContain("<span>Restored</span>");
    expect(html).not.toContain("<span>Live</span>");
    expect(html).not.toContain("<span>Not live</span>");
  });

  it("shows one badge for a target that isn't restored", () => {
    const html = renderToStaticMarkup(<TargetDetail target={workloads} planTimezone="UTC" />);
    expect(html.match(/status-badge status-badge/g)).toHaveLength(1);
  });
});

describe("RestoreSubtitle", () => {
  it("leaves out the phase when the plan has none", () => {
    const html = renderToStaticMarkup(<RestoreSubtitle planTimezone="UTC" />);
    expect(html).toBe("Saved at hibernation, read at wakeup.");
    expect(html).not.toContain("Pending");
  });

  it("names the phase when it is known", () => {
    expect(renderToStaticMarkup(<RestoreSubtitle phase="Hibernated" planTimezone="UTC" />)).toBe(
      "Saved at hibernation, read at wakeup. Plan is Hibernated.",
    );
  });

  it("adds the next wakeup", () => {
    const html = renderToStaticMarkup(<RestoreSubtitle phase="Hibernated" nextWakeUp="2026-12-05T01:00:00Z" planTimezone="UTC" />);
    expect(html).toContain("Plan is Hibernated; next wakeup ");
    expect(html.endsWith(".")).toBe(true);
    expect(renderToStaticMarkup(<RestoreSubtitle nextWakeUp="2026-12-05T01:00:00Z" planTimezone="UTC" />)).toContain(
      "read at wakeup. Next wakeup ",
    );
  });
});
