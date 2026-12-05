import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

import { FleetSetupState } from "@/components/fleet-setup-state";

describe("FleetSetupState", () => {
  it("asks for a connector first", () => {
    const html = renderToStaticMarkup(<FleetSetupState step="connector" />);
    expect(html).toContain("Create a connector first");
    expect(html).toContain("every executor except noop needs one");
    expect(html).toContain('href="/connectors/new"');
    expect(html).not.toContain('href="/plans/new"');
  });

  it("asks for a plan once a ready connector exists", () => {
    const html = renderToStaticMarkup(<FleetSetupState step="plan" />);
    expect(html).toContain("Create a plan");
    expect(html).toContain("noop");
    expect(html).toContain('href="/plans/new"');
  });

  it("falls back to a plain plan prompt while connectors are unknown", () => {
    const html = renderToStaticMarkup(<FleetSetupState step="unknown" />);
    expect(html).toContain('href="/plans/new"');
    expect(html).toContain('href="/connectors"');
  });
});
