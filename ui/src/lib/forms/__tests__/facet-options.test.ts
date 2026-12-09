import { describe, expect, it } from "vitest";
import { facetOptions } from "@/lib/forms/combobox";

describe("facetOptions", () => {
  it("leads with an empty-valued all entry, then one option per value", () => {
    expect(facetOptions(["a", "b"], "All things")).toEqual([
      { value: "", label: "All things" },
      { value: "a" },
      { value: "b" },
    ]);
  });

  it("still offers the all entry when there are no values", () => {
    expect(facetOptions([], "All things")).toEqual([{ value: "", label: "All things" }]);
  });
});
