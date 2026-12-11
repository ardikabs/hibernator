import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

import { PaginationBar } from "@/components/pagination-bar";

describe("PaginationBar", () => {
  it("renders range summary, rows-per-page options, and pagination nav", () => {
    const html = renderToStaticMarkup(
      <PaginationBar
        page={1}
        pageSize={25}
        total={42}
        onPageChange={() => undefined}
        onPageSizeChange={() => undefined}
      />,
    );

    expect(html).toContain("Showing 1–25 of 42");
    expect(html).not.toContain("total)");
    expect(html).toContain("Rows per page");
    expect(html).toContain('value="25"');
    expect(html).toContain('value="50"');
    expect(html).toContain('value="100"');
    expect(html).toContain('aria-label="Pagination"');
    expect(html).toContain('aria-current="page"');
    // Previous is disabled on page 1, Next is enabled on page 1 of 2.
    expect(html).toMatch(/<button[^>]*disabled=""[^>]*>Previous<\/button>/);
    expect(html).toMatch(/<button(?![^>]*disabled)[^>]*>Next<\/button>/);
  });

  it("shows unfiltered total when filtered and disables Next on last page", () => {
    const html = renderToStaticMarkup(
      <PaginationBar
        page={2}
        pageSize={25}
        total={42}
        unfilteredTotal={240}
        onPageChange={() => undefined}
        onPageSizeChange={() => undefined}
      />,
    );

    expect(html).toContain("Showing 26–42 of 42 (240 total)");
    expect(html).toMatch(/<button(?![^>]*disabled)[^>]*>Previous<\/button>/);
    expect(html).toMatch(/<button[^>]*disabled=""[^>]*>Next<\/button>/);
  });

  it("renders ellipses for many pages and shows loading indicator while fetching a chunk", () => {
    const html = renderToStaticMarkup(
      <PaginationBar
        page={5}
        pageSize={25}
        total={250}
        loading
        onPageChange={() => undefined}
        onPageSizeChange={() => undefined}
      />,
    );

    expect(html).toContain("Showing 101–125 of 250");
    expect(html).toContain("Loading page...");
    expect(html).toContain("pagination-bar__ellipsis");
    expect(html).toContain('aria-label="Page 5"');
  });
});
