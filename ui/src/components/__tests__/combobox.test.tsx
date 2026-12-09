import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

import { Combobox, type ComboboxOption } from "@/components/combobox";

const options: ComboboxOption[] = [
  { value: "eks", label: "EKS", description: "AWS EKS managed node groups" },
  { value: "karpenter", label: "Karpenter", description: "Karpenter node pools", note: "Needs a K8SCluster connector" },
];

function render(value: string, extra: Partial<React.ComponentProps<typeof Combobox>> = {}): string {
  return renderToStaticMarkup(
    <Combobox label="Executor type" value={value} onChange={() => undefined} options={options} {...extra} />,
  );
}

describe("Combobox", () => {
  it("renders every option in a closed listbox with descriptions", () => {
    const html = render("eks");
    expect(html).toMatch(/<ul[^>]*role="listbox"[^>]*hidden=""/);
    expect(html.match(/role="option"/g)).toHaveLength(2);
    expect(html).toContain("AWS EKS managed node groups");
    expect(html).toMatch(/data-current="true"[^>]*>.*EKS/);
  });

  it("has a toggle button that controls the list", () => {
    const html = render("eks");
    const button = /<button[^>]*>/.exec(html)?.[0] ?? "";
    expect(button).toContain('aria-label="Show all Executor type options"');
    expect(button).toContain('type="button"');
    const listId = /<ul[^>]*id="([^"]+)"/.exec(html)?.[1];
    expect(button).toContain(`aria-controls="${listId}"`);
  });

  it("shows the chosen option's note under the input", () => {
    const html = render("karpenter");
    expect(html).toMatch(/field__hint--warn[^>]*>Needs a K8SCluster connector/);
    const input = /<input[^>]*>/.exec(html)?.[0] ?? "";
    expect(input).toMatch(/aria-describedby="[^"]*-note"/);
  });

  it("marks disabled options and errors", () => {
    const html = render("x", {
      options: [{ value: "gke", disabled: true }],
      error: "Pick an executor.",
    });
    expect(html).toContain('aria-disabled="true"');
    expect(/<input[^>]*>/.exec(html)?.[0]).toContain('aria-invalid="true"');
    expect(html).toContain("Pick an executor.");
  });

  describe("strict", () => {
    const filterOptions: ComboboxOption[] = [
      { value: "", label: "All connectors" },
      { value: "aws-prod" },
      { value: "gke-staging" },
    ];

    it("shows the chosen option's label, not its raw value", () => {
      const html = render("", { strict: true, options: filterOptions });
      expect(/<input[^>]*>/.exec(html)?.[0]).toContain('value="All connectors"');
    });

    it("falls back to the raw value when no option matches it", () => {
      const html = render("retired-connector", { strict: true, options: filterOptions });
      expect(/<input[^>]*>/.exec(html)?.[0]).toContain('value="retired-connector"');
    });

    it("keeps the empty-valued option pickable and marks it current", () => {
      const html = render("", { strict: true, options: filterOptions });
      expect(html.match(/role="option"/g)).toHaveLength(3);
      expect(html).toMatch(/data-current="true"[^>]*>.*All connectors/);
    });
  });
});
