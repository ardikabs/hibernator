import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

const jar = new Map<string, string>();
let requestHeaders = new Headers();

class RedirectError extends Error {
  constructor(public readonly location: string) {
    super(`NEXT_REDIRECT ${location}`);
  }
}

vi.mock("next/headers", () => ({
  cookies: async () => ({ get: (name: string) => (jar.has(name) ? { name, value: jar.get(name)! } : undefined) }),
  headers: async () => requestHeaders,
}));
vi.mock("next/navigation", () => ({
  redirect: (location: string) => {
    throw new RedirectError(location);
  },
  usePathname: () => "/",
  useRouter: () => ({ refresh: () => {} }),
  useSearchParams: () => new URLSearchParams(),
}));

import DashboardLayout from "@/app/(dashboard)/layout";
import { issueSession, loadSessionConfig, type SessionConfig } from "@/lib/auth/session";
import { PATH_HEADER } from "@/lib/auth/refresh-client";

const SECRET = "x".repeat(40);
const ENV_KEYS = ["BFF_SESSION_SECRET", "BFF_VALKEY_ADDR", "BFF_SESSION_TTL_SECONDS"] as const;
const saved: Record<string, string | undefined> = {};

function useEnv(env: Record<string, string | undefined>) {
  for (const key of ENV_KEYS) {
    if (env[key] === undefined) {
      delete process.env[key];
    } else {
      process.env[key] = env[key];
    }
  }
}

async function cookieFor(config: SessionConfig, sid?: string): Promise<string> {
  return (await issueSession({ subject: "alice", email: "a@example.com", groups: ["dev"] }, config, sid)).token;
}

async function render(): Promise<{ kind: "redirect"; location: string } | { kind: "page"; html: string }> {
  try {
    const element = await DashboardLayout({ children: <p>dashboard-child</p> });
    return { kind: "page", html: renderToStaticMarkup(element) };
  } catch (err) {
    if (err instanceof RedirectError) {
      return { kind: "redirect", location: err.location };
    }
    throw err;
  }
}

beforeEach(() => {
  for (const key of ENV_KEYS) saved[key] = process.env[key];
  jar.clear();
  requestHeaders = new Headers({ [PATH_HEADER]: "/plans/ns/web?tab=logs" });
});

afterEach(() => {
  for (const key of ENV_KEYS) {
    if (saved[key] === undefined) delete process.env[key];
    else process.env[key] = saved[key];
  }
});

describe("dashboard layout bounce", () => {
  const REFRESH_ENV = { BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: "valkey:6379" };

  it("redirects to the refresh bounce, keeping path and query, when the hint is present and the access cookie is missing", async () => {
    useEnv(REFRESH_ENV);
    jar.set("hibernator_session_hint", "1");

    expect(await render()).toEqual({
      kind: "redirect",
      location: "/api/auth/refresh?returnTo=%2Fplans%2Fns%2Fweb%3Ftab%3Dlogs",
    });
  });

  it("redirects the same way when the access cookie is present but expired", async () => {
    useEnv(REFRESH_ENV);
    const past = loadSessionConfig({ ...REFRESH_ENV, BFF_SESSION_TTL_SECONDS: "60" });
    jar.set("hibernator_token", await cookieFor({ ...past, now: () => new Date(Date.now() - 3600_000) }, "sid1"));
    jar.set("hibernator_session_hint", "1");

    const result = await render();
    expect(result.kind).toBe("redirect");
  });

  it("shows the sign-in card, never a redirect, to an anonymous visitor", async () => {
    useEnv(REFRESH_ENV);

    const result = await render();
    expect(result.kind).toBe("page");
    expect((result as { html: string }).html).toContain("Sign in");
    expect((result as { html: string }).html).not.toContain("dashboard-child");
  });

  it("does not loop: once the failed refresh has cleared the hint, the next render shows the sign-in card", async () => {
    useEnv(REFRESH_ENV);
    jar.set("hibernator_session_hint", "1");
    const first = await render();
    expect(first.kind).toBe("redirect");

    // GET /api/auth/refresh failed: it clears the hint cookie and redirects back to returnTo.
    jar.delete("hibernator_session_hint");
    const second = await render();
    expect(second.kind).toBe("page");
    expect((second as { html: string }).html).toContain("Sign in");
  });

  it("does not bounce in fixed mode even if a stray hint cookie is present", async () => {
    useEnv({ BFF_SESSION_SECRET: SECRET });
    jar.set("hibernator_session_hint", "1");

    const result = await render();
    expect(result.kind).toBe("page");
    expect((result as { html: string }).html).toContain("Sign in");
  });

  it("renders the dashboard, not a redirect, when the access cookie is valid", async () => {
    useEnv(REFRESH_ENV);
    jar.set("hibernator_token", await cookieFor(loadSessionConfig(REFRESH_ENV), "sid1"));
    jar.set("hibernator_session_hint", "1");

    const result = await render();
    expect(result.kind).toBe("page");
    expect((result as { html: string }).html).toContain("dashboard-child");
  });

  it("renders the dashboard for a sid-less fallback cookie in best-effort refresh mode", async () => {
    useEnv(REFRESH_ENV);
    const fixedConfig = loadSessionConfig({ BFF_SESSION_SECRET: SECRET });
    jar.set("hibernator_token", await cookieFor(fixedConfig));

    const result = await render();
    expect(result.kind).toBe("page");
    expect((result as { html: string }).html).toContain("dashboard-child");
  });

  it("never redirects off-site, whatever the path header says", async () => {
    useEnv(REFRESH_ENV);
    jar.set("hibernator_session_hint", "1");
    for (const hostile of ["//evil.example/x", "https://evil.example", "/\\evil.example", "/.//evil.example"]) {
      requestHeaders = new Headers({ [PATH_HEADER]: hostile });
      const result = await render();
      expect(result).toEqual({ kind: "redirect", location: "/api/auth/refresh?returnTo=%2F" });
    }
  });

  it("falls back to the root when no path header was set", async () => {
    useEnv(REFRESH_ENV);
    jar.set("hibernator_session_hint", "1");
    requestHeaders = new Headers();

    expect(await render()).toEqual({ kind: "redirect", location: "/api/auth/refresh?returnTo=%2F" });
  });
});
