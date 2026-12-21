import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { issueSession, loadSessionConfig, type SessionConfig } from "@/lib/auth/session";
import { createMemorySessionStore, type SessionStore } from "@/lib/auth/session-store";
import { GET, POST } from "../logout/route";
import { cookieNames, expectRefreshCleared, fixedModeEnv, parseSetCookies, PUBLIC_ORIGIN, refreshModeEnv, unavailableStore } from "./helpers";

const holder = vi.hoisted(() => ({ store: null as SessionStore | null }));

vi.mock("@/lib/auth/session-store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/session-store")>()),
  resolveSessionStore: (config: { valkeyAddr?: string }) => (config.valkeyAddr ? holder.store : null),
}));

const IDENTITY = { subject: "github:alice", groups: ["org:acme"] };

function logout(accessToken?: string, extra: Record<string, string> = {}, method = "POST"): NextRequest {
  return new NextRequest(`${PUBLIC_ORIGIN}/api/auth/logout`, {
    method,
    headers: { ...(accessToken ? { cookie: `hibernator_token=${accessToken}` } : {}), ...extra },
  });
}

async function signIn(config: SessionConfig) {
  const created = await holder.store!.create(IDENTITY, {
    idleSeconds: config.idleTimeoutSeconds,
    maxAgeSeconds: config.maxAgeSeconds,
  });
  const { token } = await issueSession(IDENTITY, config, created.sid);
  return { ...created, accessToken: token };
}

const refreshTimes = (config: SessionConfig) => ({
  idleSeconds: config.idleTimeoutSeconds,
  maxAgeSeconds: config.maxAgeSeconds,
});

beforeEach(() => {
  vi.spyOn(console, "info").mockImplementation(() => {});
  vi.spyOn(console, "warn").mockImplementation(() => {});
  vi.spyOn(console, "error").mockImplementation(() => {});
  holder.store = null;
});

afterEach(() => {
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
});

describe("POST /api/auth/logout in refresh mode", () => {
  beforeEach(() => {
    refreshModeEnv();
    holder.store = createMemorySessionStore();
  });

  it("revokes the session and clears all three cookies, each with its own path", async () => {
    const config = loadSessionConfig();
    const { accessToken, refreshToken } = await signIn(config);

    const response = await POST(logout(accessToken));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ redirectUrl: "/" });
    expect(response.headers.get("cache-control")).toBe("no-store");

    const cookies = parseSetCookies(response);
    expect(cookies["hibernator_token /"].maxAge).toBe(0);
    expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
    expectRefreshCleared(cookies);
    expect(await holder.store!.refresh(refreshToken, refreshTimes(config))).toEqual({ ok: false, reason: "invalid" });
  });

  it("still revokes when the access cookie has expired", async () => {
    const config = loadSessionConfig();
    const { sid, refreshToken } = await signIn(config);
    const past = new Date(Date.now() - 3600 * 1000);
    const { token: expired } = await issueSession(IDENTITY, { ...config, now: () => past }, sid);

    const response = await POST(logout(expired));
    expect(response.status).toBe(200);
    expect(await holder.store!.refresh(refreshToken, refreshTimes(config))).toEqual({ ok: false, reason: "invalid" });
  });

  it("answers 200 and clears cookies when there is no access cookie", async () => {
    const response = await POST(logout());
    expect(response.status).toBe(200);
    expect(parseSetCookies(response)["hibernator_token /"].maxAge).toBe(0);
  });

  it("does not revoke on a token with a bad signature", async () => {
    const config = loadSessionConfig();
    const { sid, refreshToken } = await signIn(config);
    const { token } = await issueSession(IDENTITY, { ...config, secret: "another-secret-another-secret-0123456789" }, sid);

    const response = await POST(logout(token));
    expect(response.status).toBe(200);
    expect((await holder.store!.refresh(refreshToken, refreshTimes(config))).ok).toBe(true);
  });

  it("clears the cookies and answers 200 when the revoke fails in best-effort mode (default)", async () => {
    const config = loadSessionConfig();
    const { accessToken } = await signIn(config);
    holder.store = unavailableStore();

    const response = await POST(logout(accessToken));
    expect(response.status).toBe(200);
    const cookies = parseSetCookies(response);
    expect(cookies["hibernator_token /"].maxAge).toBe(0);
    expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
    expectRefreshCleared(cookies);
  });

  it("clears the cookies and answers 503 when the revoke fails and BFF_ENFORCE_SERVER_SESSION=true", async () => {
    refreshModeEnv({ enforce: true });
    const config = loadSessionConfig();
    const { accessToken } = await signIn(config);
    holder.store = unavailableStore();

    const response = await POST(logout(accessToken));
    expect(response.status).toBe(503);
    await expect(response.json()).resolves.toMatchObject({ code: "session_store_unavailable" });
    const cookies = parseSetCookies(response);
    expect(cookies["hibernator_token /"].maxAge).toBe(0);
    expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
    expectRefreshCleared(cookies);
  });
});

describe("GET /api/auth/logout in refresh mode", () => {
  beforeEach(() => {
    refreshModeEnv();
    holder.store = createMemorySessionStore();
  });

  it("revokes the session, clears all three cookies and redirects to the root", async () => {
    const config = loadSessionConfig();
    const { accessToken, refreshToken } = await signIn(config);

    const response = await GET(logout(accessToken, {}, "GET"));
    expect(response.status).toBe(302);
    expect(response.headers.get("location")).toBe("/");
    expect(response.headers.get("cache-control")).toBe("no-store");
    const cookies = parseSetCookies(response);
    expect(cookies["hibernator_token /"].maxAge).toBe(0);
    expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
    expectRefreshCleared(cookies);
    expect(await holder.store!.refresh(refreshToken, refreshTimes(config))).toEqual({ ok: false, reason: "invalid" });
  });

  it("redirects under the forwarded prefix", async () => {
    const response = await GET(logout(undefined, { "x-forwarded-prefix": "/hibernator" }, "GET"));
    expect(response.headers.get("location")).toBe("/hibernator/");
    const post = await POST(logout(undefined, { "x-forwarded-prefix": "/hibernator" }));
    expect(await post.json()).toEqual({ redirectUrl: "/hibernator/" });
  });

  it("ignores an unsafe forwarded prefix", async () => {
    for (const prefix of ["//evil.example", "/a/../b", "https://evil.example"]) {
      const response = await GET(logout(undefined, { "x-forwarded-prefix": prefix }, "GET"));
      expect(response.headers.get("location")).toBe("/");
    }
  });

  it("clears the cookies and answers 503 when the revoke fails and server sessions are enforced", async () => {
    refreshModeEnv({ enforce: true });
    const { accessToken } = await signIn(loadSessionConfig());
    holder.store = unavailableStore();

    const response = await GET(logout(accessToken, {}, "GET"));
    expect(response.status).toBe(503);
    expect(response.headers.get("location")).toBeNull();
    expectRefreshCleared(parseSetCookies(response));
  });
});

describe("logout sid fallback and cross-site GET", () => {
  beforeEach(() => {
    refreshModeEnv();
    holder.store = createMemorySessionStore();
  });

  function withCookies(cookie: string, extra: Record<string, string> = {}, method = "POST"): NextRequest {
    return new NextRequest(`${PUBLIC_ORIGIN}/api/auth/logout`, { method, headers: { cookie, ...extra } });
  }

  it("revokes via the refresh cookie sid when the access cookie is missing, garbage or expired", async () => {
    const config = loadSessionConfig();
    const past = new Date(Date.now() - 3600 * 1000);
    for (const access of [null, "garbage", "expired"]) {
      const { sid, refreshToken } = await signIn(config);
      const token =
        access === "expired" ? (await issueSession(IDENTITY, { ...config, secret: "x".repeat(40), now: () => past }, sid)).token : access;
      const cookie = [token ? `hibernator_token=${token}` : "", `hibernator_refresh=${refreshToken}`]
        .filter(Boolean)
        .join("; ");
      const revoke = vi.spyOn(holder.store!, "revoke");
      const response = await POST(withCookies(cookie));
      expect(response.status).toBe(200);
      expect(revoke).toHaveBeenCalledWith(sid);
      expect(await holder.store!.refresh(refreshToken, refreshTimes(config))).toEqual({ ok: false, reason: "invalid" });
    }
  });

  it.each([
    ["POST", POST],
    ["GET", GET],
  ] as const)("%s with only the refresh cookie revokes its sid and clears every path", async (method, handler) => {
    const config = loadSessionConfig();
    const { sid, refreshToken } = await signIn(config);
    const revoke = vi.spyOn(holder.store!, "revoke");
    const response = await handler(withCookies(`hibernator_refresh=${refreshToken}`, {}, method));
    expect(response.status).toBe(method === "POST" ? 200 : 302);
    expect(revoke).toHaveBeenCalledWith(sid);
    const cookies = parseSetCookies(response);
    expectRefreshCleared(cookies, ["/api/auth", "/api/auth/refresh"]);
    expect(cookies["hibernator_token /"].maxAge).toBe(0);
    expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
    for (const line of response.headers.getSetCookie().filter((h) => h.startsWith("hibernator_refresh="))) {
      expect(line).toMatch(/Max-Age=0/);
      expect(line).toMatch(/HttpOnly/);
      expect(line).toMatch(/SameSite=lax/i);
    }
  });

  it("clears the refresh cookie on the prefixed and old paths under a gateway prefix", async () => {
    const config = loadSessionConfig();
    const { sid, refreshToken } = await signIn(config);
    const revoke = vi.spyOn(holder.store!, "revoke");
    const response = await POST(withCookies(`hibernator_refresh=${refreshToken}`, { "x-forwarded-prefix": "/hibernator" }));
    expect(revoke).toHaveBeenCalledWith(sid);
    expectRefreshCleared(parseSetCookies(response), [
      "/hibernator/api/auth",
      "/api/auth/refresh",
      "/hibernator/api/auth/refresh",
    ]);
  });

  it("revokes nothing when no sid is available, and still clears all cookies", async () => {
    const revoke = vi.spyOn(holder.store!, "revoke");
    const response = await POST(logout());
    expect(revoke).not.toHaveBeenCalled();
    expect(cookieNames(response)).toEqual(["hibernator_refresh", "hibernator_session_hint", "hibernator_token"]);
  });

  it("does nothing on a cross-site GET except redirect to the root", async () => {
    const config = loadSessionConfig();
    const { accessToken, refreshToken } = await signIn(config);
    const revoke = vi.spyOn(holder.store!, "revoke");
    const response = await GET(logout(accessToken, { "sec-fetch-site": "cross-site", "x-forwarded-prefix": "/hibernator" }, "GET"));
    expect(response.status).toBe(302);
    expect(response.headers.get("location")).toBe("/hibernator/");
    expect(response.headers.get("cache-control")).toBe("no-store");
    expect(response.headers.getSetCookie()).toEqual([]);
    expect(revoke).not.toHaveBeenCalled();
    expect((await holder.store!.refresh(refreshToken, refreshTimes(config))).ok).toBe(true);
  });

  it("tears down on same-origin, same-site, none and absent Sec-Fetch-Site", async () => {
    for (const site of ["same-origin", "same-site", "none", undefined]) {
      const { accessToken } = await signIn(loadSessionConfig());
      const response = await GET(logout(accessToken, site ? { "sec-fetch-site": site } : {}, "GET"));
      expect(response.status).toBe(302);
      expect(parseSetCookies(response)["hibernator_token /"].maxAge).toBe(0);
    }
  });

  it("still tears down on a cross-site POST (the origin of a fetch is not a navigation)", async () => {
    const response = await POST(logout(undefined, { "sec-fetch-site": "cross-site" }));
    expect(response.status).toBe(200);
    expect(parseSetCookies(response)["hibernator_token /"].maxAge).toBe(0);
  });
});

describe("POST /api/auth/logout in fixed mode", () => {
  it("clears all three cookies and answers 200, as before", async () => {
    fixedModeEnv();
    const response = await POST(logout("whatever"));
    expect(response.status).toBe(200);
    expect(cookieNames(response)).toEqual(["hibernator_refresh", "hibernator_session_hint", "hibernator_token"]);
    expect(parseSetCookies(response)["hibernator_token /"].maxAge).toBe(0);
  });

  it("redirects GET to the root and clears all three cookies", async () => {
    fixedModeEnv();
    const response = await GET(logout("whatever", {}, "GET"));
    expect(response.status).toBe(302);
    expect(response.headers.get("location")).toBe("/");
    expect(cookieNames(response)).toEqual(["hibernator_refresh", "hibernator_session_hint", "hibernator_token"]);
  });

  it("works without any session configuration", async () => {
    vi.stubEnv("BFF_SESSION_SECRET", "");
    vi.stubEnv("BFF_VALKEY_ADDR", "");
    const response = await POST(logout());
    expect(response.status).toBe(200);
    expect(cookieNames(response)).toEqual(["hibernator_refresh", "hibernator_session_hint", "hibernator_token"]);
  });
});
