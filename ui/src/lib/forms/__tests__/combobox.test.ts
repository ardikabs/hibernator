import { describe, expect, it } from "vitest";
import {
  filterComboboxOptions,
  moveActive,
  type ComboboxOption,
} from "@/lib/forms/combobox";

const options: ComboboxOption[] = [
  { value: "eks", label: "EKS", description: "AWS EKS managed node groups" },
  { value: "rds", label: "RDS", description: "AWS RDS instances and clusters" },
  { value: "karpenter", label: "Karpenter", description: "Karpenter node pools", note: "Needs a K8SCluster connector" },
  { value: "gke", label: "GKE", description: "GCP GKE clusters", disabled: true },
];

describe("filterComboboxOptions", () => {
  it("lists every option when opened without typing", () => {
    expect(filterComboboxOptions(options, null)).toEqual(options);
  });

  it("lists every option when the text is exactly the chosen value", () => {
    // Re-opening a combobox that already holds "eks" must not hide the other executors.
    expect(filterComboboxOptions(options, "eks")).toEqual(options);
    expect(filterComboboxOptions(options, " EKS ")).toEqual(options);
  });

  it("filters on value, label and description while typing", () => {
    expect(filterComboboxOptions(options, "kar").map((o) => o.value)).toEqual(["karpenter"]);
    expect(filterComboboxOptions(options, "aws").map((o) => o.value)).toEqual(["eks", "rds"]);
    expect(filterComboboxOptions(options, "node").map((o) => o.value)).toEqual(["eks", "karpenter"]);
  });

  it("ranks name prefixes, then names, then descriptions", () => {
    expect(filterComboboxOptions(options, "r").map((o) => o.value)).toEqual(["rds", "karpenter", "eks", "gke"]);
  });

  it("returns nothing when nothing matches", () => {
    expect(filterComboboxOptions(options, "mainframe")).toEqual([]);
  });
});

describe("moveActive", () => {
  it("wraps forward and backward", () => {
    expect(moveActive(options, 0, 1)).toBe(1);
    expect(moveActive(options, 2, 1)).toBe(0);
    expect(moveActive(options, 0, -1)).toBe(2);
  });

  it("skips disabled options", () => {
    expect(moveActive(options, 2, 1)).toBe(0);
    expect(moveActive(options, -1, -1)).toBe(2);
  });

  it("starts from the first or last option when nothing is active", () => {
    expect(moveActive(options, -1, 1)).toBe(0);
  });

  it("returns -1 when every option is disabled or there are none", () => {
    expect(moveActive([], -1, 1)).toBe(-1);
    expect(moveActive([{ value: "x", disabled: true }], -1, 1)).toBe(-1);
  });
});
