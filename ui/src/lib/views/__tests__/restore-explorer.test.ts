import { describe, expect, it } from "vitest";
import type { CurrentUserResponse, ParsedApiError, RestoreResource, RestoreTarget } from "@/lib/api/types";
import {
  canUpdateRestore,
  describeRestoreChangeError,
  describeRestoreChangeResult,
  diffEntryResources,
  explorerSelectionHref,
  filterRestoreTree,
  parseImportFile,
  parseStateDraft,
  readExplorerSelection,
  restoreChangeAvailability,
} from "@/lib/views/restore-explorer";

function res(id: string, overrides: Partial<RestoreResource> = {}): RestoreResource {
  return { id, state: {}, staleCount: 0, excluded: false, ...overrides };
}

function target(name: string, resources: RestoreResource[], overrides: Partial<RestoreTarget> = {}): RestoreTarget {
  return {
    target: name,
    executor: "workloadscaler",
    inPlan: true,
    isLive: true,
    restored: false,
    version: 1,
    resources,
    ...overrides,
  };
}

const tree = [
  target("api", [res("default/Deployment/api"), res("default/Deployment/web", { excluded: true })]),
  target("db", [res("db-prod-01", { staleCount: 2 })], { isLive: false }),
  target("empty", []),
];

describe("filterRestoreTree", () => {
  it("returns every target, including empty ones, for all with no query", () => {
    expect(filterRestoreTree(tree, "all", "")).toEqual(tree);
  });

  it("keeps only excluded resources and drops targets with none", () => {
    const out = filterRestoreTree(tree, "excluded", "");
    expect(out.map((t) => t.target)).toEqual(["api"]);
    expect(out[0].resources.map((r) => r.id)).toEqual(["default/Deployment/web"]);
  });

  it("keeps only stale resources", () => {
    const out = filterRestoreTree(tree, "stale", "");
    expect(out.map((t) => t.target)).toEqual(["db"]);
  });

  it("keeps the resources of targets that are not live", () => {
    const out = filterRestoreTree(tree, "notLive", "");
    expect(out.map((t) => t.target)).toEqual(["db"]);
    expect(out[0].resources).toHaveLength(1);
  });

  it("matches the query case-insensitively against the resource id", () => {
    const out = filterRestoreTree(tree, "all", "DEPLOYMENT/WEB");
    expect(out.map((t) => t.target)).toEqual(["api"]);
    expect(out[0].resources.map((r) => r.id)).toEqual(["default/Deployment/web"]);
  });

  it("drops empty targets once a query is set", () => {
    expect(filterRestoreTree(tree, "all", "zzz")).toEqual([]);
  });

  it("combines the filter and the query", () => {
    expect(filterRestoreTree(tree, "excluded", "api")).toEqual([]);
  });

  it("does not mutate its input", () => {
    const before = JSON.stringify(tree);
    filterRestoreTree(tree, "excluded", "web");
    expect(JSON.stringify(tree)).toBe(before);
  });
});

describe("readExplorerSelection", () => {
  it("returns nothing for empty params", () => {
    expect(readExplorerSelection(new URLSearchParams(""))).toEqual({});
  });

  it("parses an encoded resource from the URL", () => {
    const sel = readExplorerSelection(new URLSearchParams("?target=t&resource=default%2FDeployment%2Fapi"));
    expect(sel).toEqual({ target: "t", resource: "default/Deployment/api" });
    expect(readExplorerSelection(new URLSearchParams(explorerSelectionHref("/p", sel).split("?")[1]))).toEqual(sel);
  });

  it("ignores empty values", () => {
    expect(readExplorerSelection(new URLSearchParams("target=&resource="))).toEqual({});
  });
});

describe("explorerSelectionHref", () => {
  it("returns the base when nothing is selected", () => {
    expect(explorerSelectionHref("/plans/ns/p/restore", {})).toBe("/plans/ns/p/restore");
  });

  it("encodes the target and resource", () => {
    expect(explorerSelectionHref("/r", { target: "t", resource: "default/Deployment/api" })).toBe(
      "/r?target=t&resource=default%2FDeployment%2Fapi",
    );
  });

  it("omits the resource when only a target is selected", () => {
    expect(explorerSelectionHref("/r", { target: "api" })).toBe("/r?target=api");
  });
});

describe("restoreChangeAvailability", () => {
  it("hides changes without a reason when the user cannot update", () => {
    expect(restoreChangeAvailability("Hibernated", false)).toEqual({ allowed: false });
  });

  it.each(["Hibernating", "WakingUp"] as const)("blocks changes while %s", (phase) => {
    expect(restoreChangeAvailability(phase, true)).toEqual({
      allowed: false,
      reason: "Wait until the plan finishes hibernating or waking up.",
    });
  });

  it.each(["Suspended", "Error", "Hibernated"] as const)("blocks changes while a runner job is still running in %s", (phase) => {
    const executions = [{ state: "Completed" }, { state: "Running" }];
    expect(restoreChangeAvailability(phase, true, executions)).toEqual({
      allowed: false,
      reason: "Wait until the runner job for this plan finishes.",
    });
  });

  it("names the phase, not the job, when both apply", () => {
    expect(restoreChangeAvailability("Hibernating", true, [{ state: "Running" }]).reason).toBe(
      "Wait until the plan finishes hibernating or waking up.",
    );
  });

  it("stays hidden without a reason when the user cannot update, even with a running job", () => {
    expect(restoreChangeAvailability("Suspended", false, [{ state: "Running" }])).toEqual({ allowed: false });
  });

  it("allows changes when no execution is running", () => {
    expect(restoreChangeAvailability("Hibernated", true, [{ state: "Completed" }, { state: "Failed" }])).toEqual({ allowed: true });
  });

  it("allows changes while hibernated", () => {
    expect(restoreChangeAvailability("Hibernated", true)).toEqual({ allowed: true });
  });

  it("allows changes with a note while active", () => {
    expect(restoreChangeAvailability("Active", true)).toEqual({
      allowed: true,
      note: "The plan is awake; this data is replaced at its next hibernation, so this change only matters if that doesn't happen first.",
    });
  });

  it("allows changes when the phase is not known yet", () => {
    expect(restoreChangeAvailability(undefined, true)).toEqual({ allowed: true });
  });
});

describe("canUpdateRestore", () => {
  function me(rules: { resource: string; actions: string[] }[]): CurrentUserResponse {
    return { permissions: { rules } } as unknown as CurrentUserResponse;
  }

  it("is false without a user", () => {
    expect(canUpdateRestore(null)).toBe(false);
  });

  it("is true when the restore rule lists update", () => {
    expect(canUpdateRestore(me([{ resource: "restore", actions: ["get", "update"] }]))).toBe(true);
  });

  it("is true for the wildcard action", () => {
    expect(canUpdateRestore(me([{ resource: "restore", actions: ["*"] }]))).toBe(true);
  });

  it("is false for read-only restore access", () => {
    expect(canUpdateRestore(me([{ resource: "restore", actions: ["get"] }]))).toBe(false);
  });

  it("ignores update on other resources", () => {
    expect(canUpdateRestore(me([{ resource: "plans", actions: ["update"] }]))).toBe(false);
  });
});

describe("parseStateDraft", () => {
  it("accepts a JSON object", () => {
    expect(parseStateDraft('{ "replicas": 3 }')).toEqual({ ok: true, state: { replicas: 3 } });
  });

  it("accepts an empty object", () => {
    expect(parseStateDraft("{}")).toEqual({ ok: true, state: {} });
  });

  it.each(["[]", "null", '"x"', "3"])("rejects %s as not an object", (text) => {
    expect(parseStateDraft(text)).toEqual({
      ok: false,
      error: 'The saved state must be a JSON object, like { "replicas": 3 }.',
    });
  });

  it("reports invalid JSON with the parser message", () => {
    const r = parseStateDraft("{");
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.error.startsWith("Enter valid JSON: ")).toBe(true);
      expect(r.error.length).toBeGreaterThan("Enter valid JSON: ".length);
    }
  });

  it("reports empty text as invalid JSON", () => {
    const r = parseStateDraft("");
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.error.startsWith("Enter valid JSON: ")).toBe(true);
    }
  });
});

describe("parseImportFile", () => {
  const entry = { target: "api", executor: "workloadscaler", version: 1, state: { a: { replicas: 1 } } };

  it("accepts an export for the same target", () => {
    expect(parseImportFile(JSON.stringify(entry), "api")).toEqual({ ok: true, entry });
  });

  it.each([
    ["an empty file", ""],
    ["invalid JSON", "{"],
    ["a single resource's state", '{"replicas":3}'],
    ["an array", "[]"],
    ["null", "null"],
    ["an empty target", '{"target":""}'],
    ["a non-string target", '{"target":3}'],
  ])("rejects %s", (_name, text) => {
    expect(parseImportFile(text, "api")).toEqual({ ok: false, error: "This file isn't a restore data export." });
  });

  it.each([
    ["no state", { target: "api", executor: "rds" }],
    ["a null state", { target: "api", state: null }],
    ["an array state", { target: "api", state: [] }],
    ["a scalar state", { target: "api", state: "x" }],
  ])("rejects an entry with %s", (_name, body) => {
    expect(parseImportFile(JSON.stringify(body), "api")).toEqual({
      ok: false,
      error: "This file has no saved state to import.",
    });
  });

  it("allows an explicit empty state", () => {
    const empty = { target: "api", state: {} };
    expect(parseImportFile(JSON.stringify(empty), "api")).toEqual({ ok: true, entry: empty });
  });

  it("rejects an export from another target", () => {
    expect(parseImportFile(JSON.stringify({ ...entry, target: "db" }), "api")).toEqual({
      ok: false,
      error: "This file is for target db, not api.",
    });
  });
});

describe("diffEntryResources", () => {
  const current = target("api", [
    res("a", { state: { replicas: 1, mode: "x" } }),
    res("b", { state: { replicas: 2 } }),
    res("c", { state: { replicas: 3 } }),
  ]);

  it("splits resources into added, removed and changed", () => {
    const incoming = { state: { a: { replicas: 1, mode: "x" }, b: { replicas: 9 }, d: { replicas: 1 } } };
    expect(diffEntryResources(current, incoming)).toEqual({ added: ["d"], removed: ["c"], changed: ["b"] });
  });

  it("ignores key order inside a resource's state", () => {
    const incoming = { state: { a: { mode: "x", replicas: 1 }, b: { replicas: 2 }, c: { replicas: 3 } } };
    expect(diffEntryResources(current, incoming)).toEqual({ added: [], removed: [], changed: [] });
  });

  it("compares nested objects regardless of key order", () => {
    const cur = target("t", [res("a", { state: { n: { x: 1, y: [{ p: 1, q: 2 }] } } })]);
    const incoming = { state: { a: { n: { y: [{ q: 2, p: 1 }], x: 1 } } } };
    expect(diffEntryResources(cur, incoming).changed).toEqual([]);
  });

  it("doesn't mistake inherited property names for incoming resources", () => {
    const cur = target("t", [res("constructor", { state: { a: 1 } }), res("toString", { state: { a: 1 } })]);
    expect(diffEntryResources(cur, { state: {} })).toEqual({ added: [], removed: ["constructor", "toString"], changed: [] });
  });

  it("treats a missing state as empty", () => {
    expect(diffEntryResources(current, {})).toEqual({ added: [], removed: ["a", "b", "c"], changed: [] });
  });

  it("sorts each list", () => {
    const cur = target("t", []);
    expect(diffEntryResources(cur, { state: { z: {}, m: {}, a: {} } }).added).toEqual(["a", "m", "z"]);
  });
});

describe("describeRestoreChangeResult", () => {
  it("names a single excluded resource", () => {
    expect(describeRestoreChangeResult("exclude", "api", ["default/Deployment/api"])).toBe(
      "Excluded default/Deployment/api from the next wakeup.",
    );
  });

  it("counts several included resources", () => {
    expect(describeRestoreChangeResult("include", "api", ["a", "b"])).toBe("Included 2 resources in the next wakeup.");
  });

  it("names a saved state", () => {
    expect(describeRestoreChangeResult("editState", "db", ["db-prod-01"])).toBe("Saved the new state of db-prod-01.");
  });

  it("names a removed resource", () => {
    expect(describeRestoreChangeResult("remove", "db", ["db-prod-01"])).toBe("Removed db-prod-01 from the restore data.");
  });

  it("counts several removed resources", () => {
    expect(describeRestoreChangeResult("remove", "db", ["a", "b", "c"])).toBe("Removed 3 resources from the restore data.");
  });

  it("names the target for an import", () => {
    expect(describeRestoreChangeResult("import", "api-workloads", [])).toBe("Imported the restore data for api-workloads.");
  });

  it("names the target for keep only", () => {
    expect(describeRestoreChangeResult("keepOnly", "api-workloads", ["a"])).toBe(
      "Updated which resources the next wakeup brings back for api-workloads.",
    );
  });
});

describe("describeRestoreChangeError", () => {
  const err = (status: number, code: string, message: string): ParsedApiError => ({ status, code, message });

  it("passes the server message for a changed restore", () => {
    expect(describeRestoreChangeError(err(409, "restore_changed", "Restore data changed. Reload."))).toBe(
      "Restore data changed. Reload.",
    );
  });

  it("passes the server message for a busy plan", () => {
    expect(describeRestoreChangeError(err(409, "plan_busy", "The plan is busy."))).toBe("The plan is busy.");
  });

  it("explains a 403", () => {
    expect(describeRestoreChangeError(err(403, "forbidden", "forbidden"))).toBe(
      "You don't have permission to change restore data for this plan.",
    );
  });

  it("passes other messages through", () => {
    expect(describeRestoreChangeError(err(400, "validation_failed", "State is invalid."))).toBe("State is invalid.");
  });
});
