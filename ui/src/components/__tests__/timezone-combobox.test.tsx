import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

// Vitest runs without the Next.js automatic JSX runtime plugin, so classic React.createElement
// calls inside shared TSX components expect React on globalThis.
(globalThis as unknown as { React: typeof React }).React = React;

import { TimezoneCombobox } from "@/components/timezone-combobox";

function render(value: string, disabled = false): string {
  return renderToStaticMarkup(
    <TimezoneCombobox label="Timezone" value={value} onChange={() => undefined} disabled={disabled} />,
  );
}

describe("TimezoneCombobox", () => {
  it("wires the input to its list as an ARIA combobox, closed until used", () => {
    const html = render("Asia/Jakarta");
    const input = /<input[^>]*>/.exec(html)?.[0] ?? "";
    expect(input).toContain('role="combobox"');
    expect(input).toContain('aria-autocomplete="list"');
    expect(input).toContain('aria-expanded="false"');
    expect(input).toContain('value="Asia/Jakarta"');
    const listId = /aria-controls="([^"]+)"/.exec(input)?.[1];
    expect(listId).toBeTruthy();
    expect(html).toContain(`id="${listId}"`);
    expect(html).toMatch(/<ul[^>]*role="listbox"[^>]*hidden=""/);
    expect(html).toMatch(/<label[^>]*for="[^"]+-input"[^>]*>Timezone<\/label>/);
  });

  it("accepts a known zone without an error", () => {
    const html = render("Europe/Berlin");
    expect(html).toContain('aria-invalid="false"');
    expect(html).not.toContain('role="alert"');
  });

  it("flags a value that is not a timezone", () => {
    const html = render("Mars/Olympus");
    expect(html).toContain('aria-invalid="true"');
    expect(html).toContain("is not a timezone this browser knows");
  });

  it("asks for a zone when empty", () => {
    expect(render("")).toContain("Pick a timezone.");
  });

  it("can be disabled", () => {
    expect(/<input[^>]*>/.exec(render("UTC", true))?.[0]).toContain("disabled");
  });
});
