import { describe, expect, it } from "vitest";
import type { PlanRestoreResponse, RestoreTarget } from "@/lib/api/types";
import {
  buildRestoreView,
  describeRestoreLoadError,
  describeRestoreTargetState,
  formatStateJson,
  summarizeResourceState,
} from "@/lib/views/restore-data";

function target(overrides: Partial<RestoreTarget> = {}): RestoreTarget {
  return {
    target: "db",
    executor: "rds",
    inPlan: true,
    isLive: true,
    restored: false,
    version: 1,
    resources: [],
    ...overrides,
  };
}

describe("describeRestoreTargetState", () => {
  it("calls live, unconsumed data ready to restore", () => {
    const s = describeRestoreTargetState(target({ isLive: true }));
    expect(s.key).toBe("live");
    expect(s.badge).toBe("Ready");
    expect(s.label).toBe("Live");
  });

  it("puts restored ahead of live, since the wakeup already used the data", () => {
    const s = describeRestoreTargetState(target({ isLive: true, restored: true }));
    expect(s.key).toBe("restored");
    expect(s.badge).toBe("Completed");
    expect(s.label).toBe("Restored");
  });

  it("calls data that is neither live nor restored not live", () => {
    const s = describeRestoreTargetState(target({ isLive: false }));
    expect(s.key).toBe("notLive");
    expect(s.badge).toBe("Degraded");
    expect(s.label).toBe("Not live");
  });

  it("reports an unreadable entry before anything else", () => {
    const s = describeRestoreTargetState(target({ error: "unreadable restore entry: bad", restored: true }));
    expect(s.key).toBe("unreadable");
    expect(s.badge).toBe("Error");
    expect(s.hint).toContain("unreadable restore entry: bad");
  });
});

describe("summarizeResourceState", () => {
  it("lists scalar fields first, in key order, and summarizes nested values", () => {
    const summary = summarizeResourceState({
      wasRunning: true,
      nodeGroups: [{ name: "a" }, { name: "b" }],
      desiredSize: 3,
      instanceClass: "db.r6g.large",
      tags: { env: "prod" },
      endpoint: null,
    });
    expect(summary.fields).toEqual([
      { key: "desiredSize", value: "3" },
      { key: "endpoint", value: "null" },
      { key: "instanceClass", value: "db.r6g.large" },
      { key: "wasRunning", value: "true" },
    ]);
    expect(summary.hiddenCount).toBe(2);
  });

  it("falls back to nested summaries when there are no scalar fields", () => {
    const summary = summarizeResourceState({ spec: { a: 1, b: 2 }, items: [1] });
    expect(summary.fields).toEqual([
      { key: "items", value: "1 item" },
      { key: "spec", value: "2 fields" },
    ]);
    expect(summary.hiddenCount).toBe(0);
  });

  it("caps the number of fields and counts the rest as hidden", () => {
    const summary = summarizeResourceState({ a: 1, b: 2, c: 3, d: 4, e: 5, f: 6 }, 4);
    expect(summary.fields.map((f) => f.key)).toEqual(["a", "b", "c", "d"]);
    expect(summary.hiddenCount).toBe(2);
  });

  it("shortens long strings", () => {
    const summary = summarizeResourceState({ id: "x".repeat(100) });
    expect(summary.fields[0]?.value.length).toBeLessThanOrEqual(48);
    expect(summary.fields[0]?.value.endsWith("…")).toBe(true);
  });

  it("handles an empty state", () => {
    expect(summarizeResourceState({})).toEqual({ fields: [], hiddenCount: 0 });
  });
});

describe("formatStateJson", () => {
  it("pretty-prints with two-space indentation", () => {
    expect(formatStateJson({ a: 1, b: { c: true } })).toBe('{\n  "a": 1,\n  "b": {\n    "c": true\n  }\n}');
  });
});

describe("buildRestoreView", () => {
  it("is empty without targets", () => {
    const view = buildRestoreView({ namespace: "team-a", plan: "app", targets: [] });
    expect(view.isEmpty).toBe(true);
    expect(view.targets).toEqual([]);
    expect(view.totalResources).toBe(0);
  });

  it("counts resources, excluded and stale entries per target and overall", () => {
    const response: PlanRestoreResponse = {
      namespace: "team-a",
      plan: "app",
      targets: [
        target({
          target: "db",
          resources: [
            { id: "a", state: {}, staleCount: 0, excluded: true },
            { id: "b", state: {}, staleCount: 2, excluded: false },
            { id: "c", state: {}, staleCount: 0, excluded: false },
          ],
        }),
        target({ target: "old", inPlan: false, isLive: false, resources: [{ id: "x", state: {}, staleCount: 0, excluded: false }] }),
      ],
    };
    const view = buildRestoreView(response);
    expect(view.isEmpty).toBe(false);
    expect(view.totalResources).toBe(4);
    expect(view.targets.map((t) => t.key)).toEqual(["db", "old"]);
    expect(view.targets[0]).toMatchObject({ resourceCount: 3, excludedCount: 1, staleCount: 1 });
    expect(view.targets[0]?.state.key).toBe("live");
    expect(view.targets[1]?.state.key).toBe("notLive");
    expect(view.targets[1]?.target.inPlan).toBe(false);
  });
});

describe("describeRestoreLoadError", () => {
  it("names the permission on access denied", () => {
    const d = describeRestoreLoadError({ status: 403, code: "forbidden", message: "insufficient permissions" }, {
      namespace: "team-a",
      name: "app",
    });
    expect(d.title).toBe("Access denied");
    expect(d.message).toContain("restore get");
    expect(d.message).toContain("team-a/app");
    expect(d.retryable).toBe(false);
  });

  it("passes the server message through for other failures", () => {
    const d = describeRestoreLoadError({ status: 500, code: "get_failed", message: "read restore data: boom" }, {
      namespace: "team-a",
      name: "app",
    });
    expect(d.title).toBe("Unable to load restore data");
    expect(d.message).toBe("read restore data: boom");
    expect(d.retryable).toBe(true);
  });
});
