import { readFileSync } from "node:fs";
import path from "node:path";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

import { ParamsEditor, paramsForValidation } from "@/components/params-editor";
import { FALLBACK_EXECUTORS, type ExecutorSummary } from "@/lib/executors/catalog";

function executor(type: string): ExecutorSummary {
  const file = path.resolve(__dirname, "../../../../pkg/executorparams/schemas", `${type}.json`);
  const base = FALLBACK_EXECUTORS.find((e) => e.type === type)!;
  return { ...base, schema: JSON.parse(readFileSync(file, "utf8")) };
}

// Pass null for an executor the catalog doesn't know.
function render(type: string, value: unknown, given?: ExecutorSummary | null): string {
  const ex = given === undefined ? executor(type) : (given ?? undefined);
  const text = typeof value === "string" ? value : JSON.stringify(value, null, 2);
  return renderToStaticMarkup(
    <ParamsEditor label="Parameters" executorType={type} executor={ex} value={text} onChange={() => undefined} />,
  );
}

describe("ParamsEditor", () => {
  it("renders RDS as a form with the selection choice, showing the option in use", () => {
    const html = render("rds", { selector: { instanceIds: ["db-1"], clusterIds: ["c-1"] } });
    expect(html).toContain("Select databases by");
    expect(html).toMatch(/<input[^>]*type="radio"[^>]*checked=""[^>]*\/><span>Instance or cluster IDs/);
    expect(html).toContain("db-1");
    // Options for other methods stay out of the way, and so do deprecated ones.
    expect(html).not.toContain(">Include all</span></span>");
    expect(html).not.toContain("(deprecated)");
    expect(html).toContain("Raw JSON");
  });

  it("shows a deprecated option when the parameters already use it", () => {
    const html = render("rds", { selector: { tags: { env: "dev" }, discoverInstances: true } });
    expect(html).toMatch(/checked=""[^>]*\/><span>Tags<span class="params-choice__deprecated"> \(deprecated\)/);
    expect(html).toContain('value="env"');
  });

  it("renders the karpenter node selector editor", () => {
    const html = render("karpenter", {
      nodeSelector: { matchLabels: { pool: "batch" }, matchExpressions: [{ key: "tier", operator: "In", values: ["a", "b"] }] },
    });
    expect(html).toMatch(/checked=""[^>]*\/><span>Label selector/);
    expect(html).toContain("matchLabels");
    expect(html).toContain('value="batch"');
    expect(html).toContain('value="a, b"');
    expect(html).toMatch(/<option value="DoesNotExist">/);
  });

  it("starts karpenter on All NodePools when there are no parameters", () => {
    expect(render("karpenter", "")).toMatch(/checked=""[^>]*\/><span>All NodePools/);
  });

  it("shows workloadscaler namespaces as names or labels", () => {
    const html = render("workloadscaler", { namespace: { selector: { team: "a" } } });
    expect(html).toContain("Select namespaces by");
    expect(html).toMatch(/checked=""[^>]*\/><span>Labels/);
  });

  it("marks required fields and lists keys it keeps but doesn't show", () => {
    const html = render("eks", { clusterName: "prod", futureKnob: 1 });
    expect(html).toMatch(/Cluster name<span class="params-field__req"> \(required\)/);
    expect(html).toContain("Kept as written, not shown in the form");
    expect(html).toContain("futureKnob");
  });

  it("falls back to raw JSON when a value doesn't fit the form", () => {
    const html = render("eks", { clusterName: 5 });
    expect(html).toContain("<textarea");
    expect(html).toContain("can&#x27;t show clusterName as written");
    expect(html).toMatch(/<button[^>]*disabled=""[^>]*>Use form/);
  });

  it("uses raw JSON without a schema, and says why", () => {
    const html = render("eks", { clusterName: "prod" }, FALLBACK_EXECUTORS.find((e) => e.type === "eks"));
    expect(html).toContain("<textarea");
    expect(html).toContain("schema isn&#x27;t available");
    expect(render("mainframe", "", null)).toContain("isn&#x27;t a known executor type");
  });

  it("flags invalid JSON", () => {
    const html = render("eks", "{ nope");
    expect(html).toContain('aria-invalid="true"');
    expect(html).toContain('role="alert"');
  });
});

describe("paramsForValidation", () => {
  it("validates empty parameters by default (plan targets require parameters)", () => {
    expect(paramsForValidation("rds", "")).toEqual({});
    expect(paramsForValidation("rds", "{}")).toEqual({});
  });

  it("skips validation for blank or empty-object parameters when allowEmpty is set", () => {
    expect(paramsForValidation("rds", "", true)).toBeUndefined();
    expect(paramsForValidation("rds", "   ", true)).toBeUndefined();
    expect(paramsForValidation("rds", "{}", true)).toBeUndefined();
  });

  it("still validates non-empty parameters when allowEmpty is set", () => {
    expect(paramsForValidation("rds", '{"selector":{"includeAll":true}}', true)).toEqual({
      selector: { includeAll: true },
    });
  });

  it("skips validation when executor type is missing or JSON is invalid", () => {
    expect(paramsForValidation("", '{"a":1}', true)).toBeUndefined();
    expect(paramsForValidation("rds", "{ bad json", true)).toBeUndefined();
  });
});
