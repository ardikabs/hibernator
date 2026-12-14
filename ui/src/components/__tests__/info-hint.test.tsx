import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { InfoHint } from "../info-hint";

describe("InfoHint", () => {
  it("renders a labelled trigger described by a closed tooltip", () => {
    const html = renderToStaticMarkup(<InfoHint label="monthly savings">How it is estimated.</InfoHint>);

    expect(html).toContain('aria-label="About monthly savings"');
    expect(html).toContain('role="tooltip"');
    expect(html).toContain('data-open="false"');
    expect(html).toContain("How it is estimated.");

    const tooltipId = /role="tooltip"/.test(html) ? /id="([^"]+)"[^>]*role="tooltip"/.exec(html)?.[1] : undefined;
    expect(tooltipId).toBeTruthy();
    expect(html).toContain(`aria-describedby="${tooltipId}"`);
  });
});
