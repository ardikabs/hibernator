import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

let pathname = "/connectors";
vi.mock("next/navigation", () => ({
  usePathname: () => pathname,
  useSearchParams: () => new URLSearchParams("q=1"),
}));

import { SignInLinks } from "@/components/sign-in-links";

describe("SignInLinks returnTo", () => {
  it("carries the browser path with exactly one prefix whichever pathname form Next reports", () => {
    for (const reported of ["/connectors", "/hibernator/connectors"]) {
      pathname = reported;
      const html = renderToStaticMarkup(<SignInLinks providers={["github"]} basePath="/hibernator" />);
      expect(html).toContain(`returnTo=${encodeURIComponent("/hibernator/connectors?q=1")}`);
      expect(html).toContain('href="/hibernator/api/auth/login/github');
      expect(html).not.toContain(encodeURIComponent("/hibernator/hibernator"));
    }
  });

  it("is unchanged without a base path", () => {
    pathname = "/connectors";
    const html = renderToStaticMarkup(<SignInLinks providers={["github"]} />);
    expect(html).toContain(`returnTo=${encodeURIComponent("/connectors?q=1")}`);
  });
});
