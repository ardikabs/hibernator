import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

// Vitest runs without the Next.js automatic JSX runtime plugin, so classic React.createElement
// calls inside shared TSX components expect React on globalThis.
(globalThis as unknown as { React: typeof React }).React = React;

import { AppFooter } from "@/components/app-footer";
import { PRODUCT_NAME } from "@/lib/brand";

describe("AppFooter", () => {
  const html = renderToStaticMarkup(<AppFooter />);

  it("names the product", () => {
    expect(html).toContain(PRODUCT_NAME);
  });

  it("offers the three appearance modes as one radio group, with System chosen by default", () => {
    expect(html).toContain("<legend");
    expect(html).toContain("Appearance");
    const radios = html.match(/<input[^>]*type="radio"[^>]*>/g) ?? [];
    expect(radios).toHaveLength(3);
    for (const radio of radios) {
      expect(radio).toContain('name="appearance"');
    }
    expect(radios.map((r) => /value="(\w+)"/.exec(r)?.[1])).toEqual(["system", "light", "dark"]);
    const checked = radios.filter((r) => /checked/.test(r));
    expect(checked).toHaveLength(1);
    expect(checked[0]).toContain('value="system"');
  });
});
