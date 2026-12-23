import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

import { FilterBar, FilterField } from "@/components/filter-bar";

describe("FilterBar", () => {
  it("renders 'Showing X of Y' when both resultCount and totalCount are provided", () => {
    const html = renderToStaticMarkup(
      <FilterBar label="Filter items" resultCount={5} totalCount={12}>
        <FilterField id="q" label="Search">
          <input id="q" type="text" />
        </FilterField>
      </FilterBar>,
    );

    expect(html).toContain("Showing 5 of 12");
  });

  it("renders 'Showing X' without 'of' when totalCount is omitted", () => {
    const html = renderToStaticMarkup(
      <FilterBar label="Filter items" resultCount={7}>
        <FilterField id="q" label="Search">
          <input id="q" type="text" />
        </FilterField>
      </FilterBar>,
    );

    expect(html).toContain("Showing 7");
    expect(html).not.toContain(" of ");
  });

  it("omits the count text when resultCount is undefined (loading state)", () => {
    const html = renderToStaticMarkup(
      <FilterBar label="Filter items" resultCount={undefined}>
        <FilterField id="q" label="Search">
          <input id="q" type="text" />
        </FilterField>
      </FilterBar>,
    );

    expect(html).not.toContain("Showing");
  });

  it("renders the Clear filters button when hasActiveFilters and onReset are provided", () => {
    const html = renderToStaticMarkup(
      <FilterBar
        label="Filter items"
        resultCount={3}
        hasActiveFilters
        onReset={() => undefined}
      >
        <FilterField id="q" label="Search">
          <input id="q" type="text" />
        </FilterField>
      </FilterBar>,
    );

    expect(html).toContain("Showing 3");
    expect(html).toContain("Clear filters");
  });
});
