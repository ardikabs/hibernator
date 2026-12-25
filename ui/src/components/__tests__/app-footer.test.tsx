import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

// Vitest runs without the Next.js automatic JSX runtime plugin, so classic React.createElement
// calls inside shared TSX components expect React on globalThis.
(globalThis as unknown as { React: typeof React }).React = React;

import { AppFooter } from "@/components/app-footer";
import { formatDisplayVersion, PRODUCT_NAME, UI_VERSION } from "@/lib/brand";

describe("AppFooter", () => {
  const html = renderToStaticMarkup(<AppFooter />);

  it("names the product followed by the UI version", () => {
    expect(html).toContain(PRODUCT_NAME);
    expect(html).toContain(UI_VERSION);
  });

  it("formats a release UI version right after Hibernator Console", () => {
    const releaseHtml = renderToStaticMarkup(<AppFooter version="1.13.0" />);
    expect(releaseHtml).toContain(`${PRODUCT_NAME} <span class="app-footer__version">v1.13.0</span>`);
    expect(formatDisplayVersion("v1.13.0")).toBe("v1.13.0");
    expect(formatDisplayVersion("dev")).toBe("dev");
    expect(formatDisplayVersion("")).toBe("dev");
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
