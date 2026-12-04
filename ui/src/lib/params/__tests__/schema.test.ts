import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import {
  buildModel,
  detectChoice,
  findField,
  findingPath,
  formatParams,
  getAt,
  parseParams,
  representProblems,
  setAt,
  switchChoice,
  unknownPaths,
  type FieldNode,
} from "@/lib/params/schema";

// The real generated schemas, so these tests break if the generator and the UI drift apart.
function schemaFor(type: string): Record<string, unknown> {
  const file = path.resolve(__dirname, "../../../../../pkg/executorparams/schemas", `${type}.json`);
  return JSON.parse(readFileSync(file, "utf8")) as Record<string, unknown>;
}

function child(node: FieldNode, key: string): FieldNode {
  const found = node.children?.find((c) => c.key === key);
  if (!found) {
    throw new Error(`no field ${key} under ${node.path.join(".") || "(root)"}`);
  }
  return found;
}

describe("duration pattern", () => {
  it("compiles as a JavaScript RegExp and accepts what Go's time.ParseDuration accepts", () => {
    const timeout = child(child(buildModel(schemaFor("rds")), "awaitCompletion"), "timeout");
    expect(timeout.pattern).toBeDefined();
    const re = new RegExp(timeout.pattern as string);
    for (const ok of ["0", "-0", "5m", "+5m", "-1h", ".5s", "1.s", "1h30m", "10µs", "10μs"]) {
      expect(re.test(ok), ok).toBe(true);
    }
    for (const bad of ["", "1", "00", ".", "1d", "1 h", "1h ", "--1h", "1H"]) {
      expect(re.test(bad), bad).toBe(false);
    }
  });
});

describe("buildModel", () => {
  it("classifies every widget the executors use", () => {
    const rds = buildModel(schemaFor("rds"));
    const selector = child(rds, "selector");
    expect(selector.kind).toBe("object");
    expect(child(selector, "tags").kind).toBe("keyValue");
    expect(child(selector, "tags").deprecated).toBe(true);
    expect(child(selector, "tagSelector").kind).toBe("tagSelector");
    expect(child(selector, "tagSelector").description).toContain("expression-based");
    expect(child(selector, "instanceIds").kind).toBe("stringList");
    expect(child(selector, "includeAll").kind).toBe("boolean");
    expect(child(child(rds, "awaitCompletion"), "timeout").kind).toBe("duration");

    const karpenter = buildModel(schemaFor("karpenter"));
    expect(child(karpenter, "nodeSelector").kind).toBe("labelSelector");

    const eks = buildModel(schemaFor("eks"));
    expect(child(eks, "clusterName").required).toBe(true);
    expect(child(eks, "awaitCompletion").required).toBe(false);
    const nodeGroups = child(eks, "nodeGroups");
    expect(nodeGroups.kind).toBe("objectList");
    expect(nodeGroups.children?.map((c) => c.key)).toEqual(["name"]);

    const noop = buildModel(schemaFor("noop"));
    expect(child(noop, "failureMode").kind).toBe("enum");
    expect(child(noop, "failureMode").enum).toEqual(["none", "shutdown", "wakeup", "both"]);
    expect(child(noop, "randomDelaySeconds")).toMatchObject({ kind: "integer", minimum: 0, maximum: 30 });
  });

  it("keeps the tag selector operators from the schema", () => {
    const ec2 = buildModel(schemaFor("ec2"));
    const ts = child(child(ec2, "selector"), "tagSelector");
    expect(ts.operators).toEqual(["In", "NotIn", "Exists", "DoesNotExist", "Matches", "NotMatches"]);
    const ls = child(buildModel(schemaFor("karpenter")), "nodeSelector");
    expect(ls.operators).toEqual(["In", "NotIn", "Exists", "DoesNotExist"]);
  });

  it("attaches choice groups to the object they belong to", () => {
    const rds = buildModel(schemaFor("rds"));
    const choices = child(rds, "selector").choices ?? [];
    expect(choices).toHaveLength(1);
    expect(choices[0].options.map((o) => o.label)).toContain("Include all");
    expect(buildModel(schemaFor("karpenter")).choices?.[0].options[0]).toMatchObject({
      label: "All NodePools",
      fields: [],
    });
  });
});

describe("setAt and getAt", () => {
  it("sets nested values without touching unknown keys", () => {
    const start = { selector: { tags: { a: "1" }, futureField: true }, extra: 1 };
    const next = setAt(start, ["selector", "instanceIds"], ["db-1"]);
    expect(next).toEqual({ selector: { tags: { a: "1" }, futureField: true, instanceIds: ["db-1"] }, extra: 1 });
    expect(start.selector).not.toHaveProperty("instanceIds");
    expect(getAt(next, ["selector", "instanceIds"])).toEqual(["db-1"]);
  });

  it("removes empty values and the objects they leave empty", () => {
    const start = { awaitCompletion: { timeout: "5m" }, clusterName: "prod" };
    expect(setAt(start, ["awaitCompletion", "timeout"], "")).toEqual({ clusterName: "prod" });
    expect(setAt({ a: { b: ["x"] } }, ["a", "b"], [])).toEqual({});
    expect(setAt({ a: { enabled: true } }, ["a", "enabled"], false)).toEqual({});
  });

  it("keeps zero for numbers", () => {
    expect(setAt({}, ["randomDelaySeconds"], 0)).toEqual({ randomDelaySeconds: 0 });
  });
});

describe("choices", () => {
  const ec2 = buildModel(schemaFor("ec2"));
  const ec2Choice = child(ec2, "selector").choices![0];
  const karpenter = buildModel(schemaFor("karpenter"));
  const karpenterChoice = karpenter.choices![0];

  it("detects the option the existing values use", () => {
    expect(detectChoice({ tags: { a: "b" } }, ec2Choice)).toBe(0);
    expect(detectChoice({ tagSelector: { matchTags: { a: "b" } } }, ec2Choice)).toBe(1);
    // The tag selector narrows instance IDs too: both set means the instance IDs option.
    expect(detectChoice({ instanceIds: ["i-1"], tagSelector: { matchTags: { a: "b" } } }, ec2Choice)).toBe(2);
    expect(detectChoice(undefined, ec2Choice)).toBe(-1);
    expect(detectChoice({}, karpenterChoice)).toBe(0);
    expect(detectChoice({ nodePools: ["a"] }, karpenterChoice)).toBe(2);
  });

  it("switching clears the other options' fields and keeps shared and free fields", () => {
    const value = { instanceIds: ["i-1"], tagSelector: { matchTags: { a: "b" } }, futureField: 1 };
    expect(switchChoice(value, ec2Choice, 1)).toEqual({ tagSelector: { matchTags: { a: "b" } }, futureField: 1 });
    expect(switchChoice(value, ec2Choice, 0)).toEqual({ futureField: 1 });
    const params = { nodeSelector: { matchLabels: { a: "b" } }, awaitCompletion: { enabled: true } };
    expect(switchChoice(params, karpenterChoice, 0)).toEqual({ awaitCompletion: { enabled: true } });
  });
});

describe("unknownPaths", () => {
  it("lists keys the schema doesn't know, at any depth, without looking inside maps", () => {
    const rds = buildModel(schemaFor("rds"));
    const params = {
      selector: { tags: { anything: "goes" }, futureFilter: "x" },
      extra: 1,
      awaitCompletion: { enabled: true },
    };
    expect(unknownPaths(rds, params)).toEqual(["selector.futureFilter", "extra"]);
  });
});

describe("representProblems", () => {
  it("accepts values that fit the schema", () => {
    const eks = buildModel(schemaFor("eks"));
    expect(representProblems(eks, { clusterName: "prod", nodeGroups: [{ name: "a" }], other: [1] })).toEqual([]);
  });

  it("reports values the form can't show, such as a number for a string", () => {
    const eks = buildModel(schemaFor("eks"));
    expect(representProblems(eks, { clusterName: 5 })).toEqual(["clusterName"]);
    expect(representProblems(eks, { nodeGroups: "a" })).toEqual(["nodeGroups"]);
    const rds = buildModel(schemaFor("rds"));
    expect(representProblems(rds, { selector: { tags: { a: 1 } } })).toEqual(["selector.tags"]);
  });
});

describe("findingPath", () => {
  const rds = buildModel(schemaFor("rds"));
  it("finds the field a validator message names", () => {
    expect(findingPath("selector.tags and selector.excludeTags are mutually exclusive", rds)).toBe("selector.tags");
    expect(findingPath("awaitCompletion.timeout has invalid duration format: x", rds)).toBe("awaitCompletion.timeout");
    expect(
      findingPath("at least one of discoverInstances or discoverClusters must be explicitly set to true", rds),
    ).toBe("selector.discoverInstances");
    const eks = buildModel(schemaFor("eks"));
    expect(findingPath("clusterName is required", eks)).toBe("clusterName");
    expect(findingPath('unknown parameter "bogus" for executor type "eks"', eks)).toBe("bogus");
  });

  it("returns undefined when no field is named", () => {
    expect(findingPath("invalid JSON format", rds)).toBeUndefined();
  });
});

describe("parseParams and formatParams", () => {
  it("round-trips, treating blank as no parameters", () => {
    expect(parseParams("")).toEqual({ ok: true, value: {} });
    expect(parseParams("  ")).toEqual({ ok: true, value: {} });
    expect(parseParams('{"a":1}')).toEqual({ ok: true, value: { a: 1 } });
    expect(parseParams("[1]")).toMatchObject({ ok: false });
    expect(parseParams("{")).toMatchObject({ ok: false });
    expect(formatParams({})).toBe("");
    expect(formatParams({ a: 1 })).toBe('{\n  "a": 1\n}');
  });
});

describe("findField", () => {
  it("finds a node by dotted path", () => {
    const rds = buildModel(schemaFor("rds"));
    expect(findField(rds, "selector.tagSelector")?.kind).toBe("tagSelector");
    expect(findField(rds, "nope")).toBeUndefined();
  });
});
