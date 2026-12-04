import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

import { SyncIndicator } from "@/components/sync-indicator";

describe("SyncIndicator", () => {
  // Outside a provider the context reports "connecting".
  const html = renderToStaticMarkup(<SyncIndicator />);

  it("is a button that discloses the sync details, closed at first", () => {
    const button = /<button[^>]*>/.exec(html)?.[0] ?? "";
    expect(button).toContain('type="button"');
    expect(button).toContain('aria-expanded="false"');
    expect(html).not.toContain("sync-indicator__popover");
  });

  it("shows the short label and announces only the connection state", () => {
    expect(html).toContain("Connecting…");
    const status = html.match(/<[^>]*role="status"[^>]*>([^<]*)</g) ?? [];
    expect(status).toHaveLength(1);
    expect(status[0]).toContain("Connecting to the controller");
  });
});
