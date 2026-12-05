import { describe, expect, it } from "vitest";
import { executorEditorKey, executorOptions, FALLBACK_EXECUTORS, findExecutor } from "@/lib/executors/catalog";

describe("FALLBACK_EXECUTORS", () => {
  it("covers every executor the old hardcoded list offered, and noop", () => {
    const types = FALLBACK_EXECUTORS.map((e) => e.type);
    for (const t of ["eks", "rds", "ec2", "karpenter", "cloudsql", "gke", "workloadscaler", "noop"]) {
      expect(types).toContain(t);
    }
    expect(FALLBACK_EXECUTORS.every((e) => e.schema === undefined)).toBe(true);
  });
});

describe("executorOptions", () => {
  it("marks executors that don't work with the chosen connector kind, without hiding them", () => {
    const options = executorOptions(FALLBACK_EXECUTORS, "CloudProvider");
    expect(options.map((o) => o.value)).toEqual(FALLBACK_EXECUTORS.map((e) => e.type));
    expect(options.find((o) => o.value === "karpenter")?.note).toBe("Needs a K8SCluster connector");
    expect(options.find((o) => o.value === "rds")?.note).toBeUndefined();
    expect(options.find((o) => o.value === "noop")?.note).toBeUndefined();
    expect(options.every((o) => !o.disabled)).toBe(true);

    const k8s = executorOptions(FALLBACK_EXECUTORS, "K8SCluster");
    expect(k8s.find((o) => o.value === "rds")?.note).toBe("Needs a CloudProvider connector");
    expect(k8s.find((o) => o.value === "workloadscaler")?.note).toBeUndefined();
  });

  it("labels preview executors", () => {
    const gke = executorOptions(FALLBACK_EXECUTORS, "K8SCluster").find((o) => o.value === "gke");
    expect(gke?.meta).toBe("Preview");
    expect(gke?.label).toBe("gke");
    expect(gke?.description).toContain("GKE");
  });
});

describe("findExecutor", () => {
  it("finds by type, ignoring surrounding spaces", () => {
    expect(findExecutor(FALLBACK_EXECUTORS, " rds ")?.displayName).toBe("RDS");
    expect(findExecutor(FALLBACK_EXECUTORS, "mainframe")).toBeUndefined();
  });
});

describe("executorEditorKey", () => {
  it("changes only when the typed text resolves to a different executor", () => {
    // Typing "rds" one key at a time passes through "r" and "rd", which name no executor.
    const keys = ["", "r", "rd", "rds", "rds ", " rds"].map((t) => executorEditorKey(FALLBACK_EXECUTORS, t));
    expect(keys).toEqual(["", "", "", "rds", "rds", "rds"]);
    expect(executorEditorKey(FALLBACK_EXECUTORS, "ec2")).toBe("ec2");
    expect(executorEditorKey(FALLBACK_EXECUTORS, "mainframe")).toBe("");
  });
});
