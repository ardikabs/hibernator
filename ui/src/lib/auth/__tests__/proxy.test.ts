import { describe, expect, it } from "vitest";
import { NextRequest } from "next/server";
import { config, proxy } from "@/proxy";
import { PATH_HEADER } from "@/lib/auth/refresh-client";

// The matcher patterns are path-to-regexp; the cases below only need the simple forms used.
function matches(pathname: string): boolean {
  return config.matcher.some((pattern) => {
    const source = pattern.replace(/\/:path\*/g, "(/.*)?");
    return new RegExp(`^${source}$`).test(pathname);
  });
}

function forwardedHeader(url: string, extra: Record<string, string> = {}): string | null {
  const response = proxy(new NextRequest(url, { headers: extra }));
  // NextResponse.next({ request: { headers } }) lists forwarded headers under this response header.
  const overridden = response.headers.get("x-middleware-override-headers") ?? "";
  if (!overridden.split(",").includes(PATH_HEADER)) {
    return null;
  }
  return response.headers.get(`x-middleware-request-${PATH_HEADER}`);
}

describe("path proxy", () => {
  it("matches the dashboard pages and nothing else", () => {
    for (const path of ["/", "/connectors", "/connectors/kube/ns/a", "/exceptions", "/plans/ns/web", "/timeline", "/upcoming"]) {
      expect(matches(path), path).toBe(true);
    }
    for (const path of [
      "/api/auth/refresh",
      "/api/v1/plans",
      "/_next/static/x.js",
      "/_hibernator/icon.svg",
      "/_hibernator/favicon.ico",
      "/_hibernator/apple-icon.png",
      "/favicon.ico",
      "/icon.svg",
      "/apple-icon.png",
    ]) {
      expect(matches(path), path).toBe(false);
    }
  });

  it("exposes the path and query to the layout", () => {
    expect(forwardedHeader("http://ui.test/plans/ns/web?tab=logs")).toBe("/plans/ns/web?tab=logs");
    expect(forwardedHeader("http://ui.test/")).toBe("/");
  });

  it("drops the RSC marker the router adds, so a bounce never returns to a payload URL", () => {
    expect(forwardedHeader("http://ui.test/plans/ns/web?tab=logs&_rsc=abc12")).toBe("/plans/ns/web?tab=logs");
    expect(forwardedHeader("http://ui.test/timeline?_rsc=abc12")).toBe("/timeline");
  });

  it("overwrites a header the client sent itself", () => {
    expect(forwardedHeader("http://ui.test/timeline", { [PATH_HEADER]: "//evil.example" })).toBe("/timeline");
  });
});
