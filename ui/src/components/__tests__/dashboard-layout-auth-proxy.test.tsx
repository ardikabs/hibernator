import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

let requestHeaders = new Headers();
const verify = vi.fn();
let verifier: { verify: typeof verify } | null = { verify };
let resolveError: Error | null = null;
const cookiesSpy = vi.fn();

vi.mock("next/headers", () => ({
  cookies: async () => {
    cookiesSpy();
    return { get: () => undefined };
  },
  headers: async () => requestHeaders,
}));
vi.mock("next/navigation", () => ({
  redirect: () => {
    throw new Error("must not redirect in auth-proxy mode");
  },
  usePathname: () => "/hibernator/connectors",
  useRouter: () => ({ refresh: () => {} }),
  useSearchParams: () => new URLSearchParams(),
}));
vi.mock("@/lib/auth/auth-proxy", async () => {
  const actual = await vi.importActual<typeof import("@/lib/auth/auth-proxy")>("@/lib/auth/auth-proxy");
  return { ...actual, resolveAuthProxyVerifier: () => {
      if (resolveError) {
        throw resolveError;
      }
      return verifier;
    },
  };
});

import DashboardLayout from "@/app/(dashboard)/layout";
import { AuthProxyAuthError, AuthProxyConfigError, AuthProxyUnavailableError } from "@/lib/auth/auth-proxy";
import { getClientAuthMode } from "@/lib/api/client";
import { getClientBasePath } from "@/lib/base-path";

async function render(): Promise<string> {
  return renderToStaticMarkup(await DashboardLayout({ children: <p>dashboard-child</p> }));
}

beforeEach(() => {
  verify.mockReset();
  cookiesSpy.mockReset();
  verifier = { verify };
  resolveError = null;
  requestHeaders = new Headers({ authorization: "Bearer t", "x-forwarded-prefix": "/hibernator" });
});

describe("dashboard layout in auth-proxy mode", () => {
  it("builds the principal from the request headers and renders the dashboard under the prefix", async () => {
    verify.mockResolvedValue({ subject: "alice", email: "a@example.com", groups: ["dev"] });

    const html = await render();

    expect(verify).toHaveBeenCalledWith(requestHeaders);
    expect(html).toContain("dashboard-child");
    expect(html).toContain("a@example.com");
    expect(html).toContain('href="/hibernator/connectors"');
    expect(html).not.toContain("Sign in");
    expect(cookiesSpy).not.toHaveBeenCalled();
    // Server renders never write the browser-only runtime values.
    expect(getClientAuthMode()).toBe("session");
        expect(getClientBasePath()).toBe("");
  });

  it("shows a Session expired panel with a reload button when verification fails", async () => {
    verify.mockRejectedValue(new AuthProxyAuthError(401, "expired"));

    const html = await render();

    expect(html).toContain("Session expired");
    expect(html).toContain("Reload");
    expect(html).not.toContain("dashboard-child");
    expect(html).not.toContain("/api/auth/login");
  });

  it("shows a separate unavailable panel, not Session expired, when the JWKS cannot be reached", async () => {
    verify.mockRejectedValue(new AuthProxyUnavailableError());

    const html = await render();

    expect(html).toContain("Authentication service unavailable");
    expect(html).toContain("Reload");
    expect(html).not.toContain("Session expired");
    expect(html).not.toContain("dashboard-child");
  });

  it("renders a fixed misconfiguration banner without the error message", async () => {
    resolveError = new AuthProxyConfigError("AUTH_PROXY_JWKS_URL secret-detail is required");
    const error = vi.spyOn(console, "error").mockImplementation(() => {});

    const html = await render();

    expect(html).toContain("Auth proxy is misconfigured");
    expect(html).toContain("Check the BFF logs");
    expect(html).not.toContain("secret-detail");
    expect(html).not.toContain("dashboard-child");
    expect(error).toHaveBeenCalledTimes(1);
    expect(String(error.mock.calls[0][0])).toContain("AuthProxyConfigError");
    expect(String(error.mock.calls[0][0])).not.toContain("secret-detail");
    error.mockRestore();
  });

  it("rethrows unexpected verifier errors", async () => {
    verify.mockRejectedValue(new Error("jwks down"));
    await expect(render()).rejects.toThrow("jwks down");
  });
});
