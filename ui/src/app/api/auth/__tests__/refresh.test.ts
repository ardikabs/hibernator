import { decodeJwt } from "jose";
import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { loadSessionConfig, readSession } from "@/lib/auth/session";
import { createMemorySessionStore, type SessionStore } from "@/lib/auth/session-store";
import { GET, POST } from "../refresh/route";
import { cookieNames, expectRefreshCleared, fixedModeEnv, parseSetCookies, PUBLIC_ORIGIN, refreshModeEnv, unavailableStore } from "./helpers";

const holder = vi.hoisted(() => ({ store: null as SessionStore | null }));

vi.mock("@/lib/auth/session-store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/session-store")>()),
  resolveSessionStore: (config: { valkeyAddr?: string }) => (config.valkeyAddr ? holder.store : null),
}));

const IDENTITY = { subject: "github:alice", email: "alice@example.test", groups: ["org:acme"] };

async function signedInSession() {
  const config = loadSessionConfig();
  const created = await holder.store!.create(IDENTITY, {
    idleSeconds: config.idleTimeoutSeconds,
    maxAgeSeconds: config.maxAgeSeconds,
  });
  return created;
}

function post(headers: Record<string, string> = {}, refreshToken?: string): NextRequest {
  return new NextRequest(`${PUBLIC_ORIGIN}/api/auth/refresh`, {
    method: "POST",
    headers: {
      "x-requested-with": "hibernator",
      ...(refreshToken ? { cookie: `hibernator_refresh=${refreshToken}` } : {}),
      ...headers,
    },
  });
}

function get(returnTo: string | null, refreshToken?: string): NextRequest {
  const query = returnTo === null ? "" : `?returnTo=${encodeURIComponent(returnTo)}`;
  return new NextRequest(`${PUBLIC_ORIGIN}/api/auth/refresh${query}`, {
    headers: refreshToken ? { cookie: `hibernator_refresh=${refreshToken}` } : {},
  });
}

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

describe("POST /api/auth/refresh", () => {
  describe("in refresh mode", () => {
    let nowMs = 1_700_000_000_000;

    beforeEach(() => {
      nowMs = 1_700_000_000_000;
      refreshModeEnv();
      holder.store = createMemorySessionStore({ now: () => nowMs });
    });

    it("issues a new access cookie with the same sid, rotates the refresh cookie, and slides the hint", async () => {
      const { sid, refreshToken } = await signedInSession();
      const response = await POST(post({ origin: PUBLIC_ORIGIN, "sec-fetch-site": "same-origin" }, refreshToken));
      expect(response.status).toBe(200);

      const config = loadSessionConfig();
      const cookies = parseSetCookies(response);
      const access = cookies["hibernator_token /"];
      expect(access.maxAge).toBe(config.idleTimeoutSeconds);
      const claims = decodeJwt(access.value);
      expect(claims.exp! - claims.iat!).toBe(config.ttlSeconds);
      const principal = await readSession(access.value, config);
      expect(principal.sid).toBe(sid);
      expect(principal.subject).toBe("github:alice");
      expect(principal.groups).toEqual(["org:acme"]);
      expect(principal.expiresAt.getTime()).toBe(claims.exp! * 1000);

      const body = (await response.json()) as { expiresAt: string };
      expect(body.expiresAt).toBe(principal.expiresAt.toISOString());

      const refresh = cookies["hibernator_refresh /api/auth"];
      expect(refresh.value).not.toBe(refreshToken);
      expect(refresh.value.startsWith(`${sid}.`)).toBe(true);
      expect(refresh.maxAge).toBe(config.idleTimeoutSeconds);
      const hint = cookies["hibernator_session_hint /"];
      expect(hint.value).toBe("1");
      expect(hint.maxAge).toBe(config.idleTimeoutSeconds);
    });

    it("scopes the rotated cookie under the gateway prefix and expires old paths, keeping attributes", async () => {
      const { refreshToken } = await signedInSession();
      const response = await POST(post({ "x-forwarded-prefix": "/hibernator" }, refreshToken));
      expect(response.status).toBe(200);
      const lines = response.headers.getSetCookie().filter((h) => h.startsWith("hibernator_refresh="));
      expect(lines).toHaveLength(3);
      expect(lines[0]).toMatch(/Path=\/hibernator\/api\/auth;/);
      expect(lines[0]).toMatch(/HttpOnly/);
      expect(lines[0]).toMatch(/SameSite=lax/i);
      expect(lines[0]).not.toMatch(/Secure/);
      expect(lines.slice(1).sort()).toEqual(
        [
          "hibernator_refresh=; Path=/api/auth/refresh; Max-Age=0; HttpOnly; SameSite=Lax",
          "hibernator_refresh=; Path=/hibernator/api/auth/refresh; Max-Age=0; HttpOnly; SameSite=Lax",
        ].sort(),
      );
    });

    it("prefers the new-path cookie when a stale old-path cookie is also sent", async () => {
      const { refreshToken } = await signedInSession();
      // A browser sends the longer (old) path first; the stale value must not be the one used.
      const request = new NextRequest(`${PUBLIC_ORIGIN}/api/auth/refresh`, {
        method: "POST",
        headers: {
          "x-requested-with": "hibernator",
          cookie: `hibernator_refresh=stale.value; hibernator_refresh=${refreshToken}`,
        },
      });
      const response = await POST(request);
      expect(response.status).toBe(200);
    });

    it("handles a concurrent retry within the grace window without overwriting the rotated refresh cookie", async () => {
      const { refreshToken } = await signedInSession();
      const first = await POST(post({}, refreshToken));
      expect(first.status).toBe(200);
      const rotated = parseSetCookies(first)["hibernator_refresh /api/auth"].value;
      expect(rotated).not.toBe(refreshToken);

      // Second tab presents the previous token within the 15 s grace window.
      nowMs += 2000;
      const second = await POST(post({}, refreshToken));
      expect(second.status).toBe(200);
      const config = loadSessionConfig();
      const secondCookies = parseSetCookies(second);
      const secondAccess = secondCookies["hibernator_token /"];
      expect(secondAccess).toBeDefined();
      expect(secondAccess.maxAge).toBe(config.idleTimeoutSeconds);
      const secondClaims = decodeJwt(secondAccess.value);
      expect(secondClaims.exp! - secondClaims.iat!).toBe(config.ttlSeconds);
      expect(secondCookies["hibernator_session_hint /"]).toBeDefined();
      expect(secondCookies["hibernator_refresh /api/auth"]).toBeUndefined();

      // The rotated token from the first tab continues to work.
      expect((await POST(post({}, rotated))).status).toBe(200);
    });

    it("revokes the entire session when a rotated token is replayed after the grace window", async () => {
      const { sid, refreshToken } = await signedInSession();
      const first = await POST(post({}, refreshToken));
      const rotated = parseSetCookies(first)["hibernator_refresh /api/auth"].value;

      nowMs += 20_000; // past the 15 s grace window
      const replay = await POST(post({}, refreshToken));
      expect(replay.status).toBe(401);
      await expect(replay.json()).resolves.toMatchObject({ code: "unauthorized" });
      expectRefreshCleared(parseSetCookies(replay));
      expect(parseSetCookies(replay)["hibernator_session_hint /"].maxAge).toBe(0);

      // The victim's rotated token was also revoked.
      expect((await POST(post({}, rotated))).status).toBe(401);

      // Reuse warning logged with sid only, never a secret.
      const warnings = vi.mocked(console.warn).mock.calls.flat().join("\n");
      expect(warnings).toContain(`sid=${sid}`);
      expect(warnings).not.toContain(refreshToken.split(".")[1]);
      expect(warnings).not.toContain(rotated.split(".")[1]);
    });

    it("accepts a request with no Origin header", async () => {
      const { refreshToken } = await signedInSession();
      const response = await POST(post({}, refreshToken));
      expect(response.status).toBe(200);
    });

    it("rejects a missing X-Requested-With header with 403 and leaves the session alone", async () => {
      const { refreshToken } = await signedInSession();
      const request = new NextRequest(`${PUBLIC_ORIGIN}/api/auth/refresh`, {
        method: "POST",
        headers: { cookie: `hibernator_refresh=${refreshToken}` },
      });
      const response = await POST(request);
      expect(response.status).toBe(403);
      await expect(response.json()).resolves.toMatchObject({ code: "forbidden" });
      expect(cookieNames(response)).toEqual([]);
      expect((await POST(post({}, refreshToken))).status).toBe(200);
    });

    it("rejects a wrong X-Requested-With value", async () => {
      const { refreshToken } = await signedInSession();
      const response = await POST(post({ "x-requested-with": "XMLHttpRequest" }, refreshToken));
      expect(response.status).toBe(403);
    });

    it("rejects a foreign Origin with 403", async () => {
      const { refreshToken } = await signedInSession();
      const response = await POST(post({ origin: "https://evil.example.test" }, refreshToken));
      expect(response.status).toBe(403);
      await expect(response.json()).resolves.toMatchObject({ code: "forbidden" });
      expect(cookieNames(response)).toEqual([]);
    });

    it("rejects an opaque Origin", async () => {
      const { refreshToken } = await signedInSession();
      expect((await POST(post({ origin: "null" }, refreshToken))).status).toBe(403);
    });

    it("rejects Sec-Fetch-Site cross-site", async () => {
      const { refreshToken } = await signedInSession();
      const response = await POST(post({ "sec-fetch-site": "cross-site" }, refreshToken));
      expect(response.status).toBe(403);
    });

    it("answers 401 and clears the refresh and hint cookies for an invalid token", async () => {
      const { sid } = await signedInSession();
      const forged = `${sid}.${"A".repeat(43)}`;
      const response = await POST(post({}, forged));
      expect(response.status).toBe(401);
      await expect(response.json()).resolves.toMatchObject({ code: "unauthorized" });

      const cookies = parseSetCookies(response);
      expectRefreshCleared(cookies);
      expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
      expect(cookieNames(response)).not.toContain("hibernator_token");
    });

    it("answers 401 when the refresh cookie is missing", async () => {
      const response = await POST(post());
      expect(response.status).toBe(401);
      expect(parseSetCookies(response)["hibernator_session_hint /"].maxAge).toBe(0);
    });

    it("does not end the session when a wrong secret is presented", async () => {
      const { sid, refreshToken } = await signedInSession();
      await POST(post({}, `${sid}.${"A".repeat(43)}`));
      expect((await POST(post({}, refreshToken))).status).toBe(200);
    });

    it("answers 503 and clears nothing when the store is unavailable", async () => {
      const { refreshToken } = await signedInSession();
      holder.store = unavailableStore();
      const response = await POST(post({}, refreshToken));
      expect(response.status).toBe(503);
      await expect(response.json()).resolves.toMatchObject({ code: "session_store_unavailable" });
      expect(cookieNames(response)).toEqual([]);
    });

    it("never writes the refresh token or the secret to a log line", async () => {
      const { refreshToken } = await signedInSession();
      await POST(post({}, refreshToken));
      await POST(post({}, `${refreshToken.split(".")[0]}.${"B".repeat(43)}`));
      holder.store = unavailableStore();
      await POST(post({}, refreshToken));
      const logged = [console.info, console.warn, console.error]
        .flatMap((fn) => vi.mocked(fn).mock.calls)
        .flat()
        .join("\n");
      expect(logged).not.toContain(refreshToken.split(".")[1]);
      expect(logged).not.toContain("B".repeat(43));
    });
  });

  describe("in fixed mode", () => {
    it("answers 404 refresh_disabled and sets no cookie", async () => {
      fixedModeEnv();
      const response = await POST(post());
      expect(response.status).toBe(404);
      await expect(response.json()).resolves.toMatchObject({ code: "refresh_disabled" });
      expect(cookieNames(response)).toEqual([]);
    });
  });
});

describe("GET /api/auth/refresh", () => {
  describe("in refresh mode", () => {
    beforeEach(() => {
      refreshModeEnv();
      holder.store = createMemorySessionStore();
    });

    it("redirects to returnTo with fresh cookies and a rotated refresh token", async () => {
      const { sid, refreshToken } = await signedInSession();
      const response = await GET(get("/plans?ns=a", refreshToken));
      expect(response.status).toBe(302);
      expect(response.headers.get("location")).toBe(`${PUBLIC_ORIGIN}/plans?ns=a`);

      const config = loadSessionConfig();
      const cookies = parseSetCookies(response);
      const access = cookies["hibernator_token /"];
      expect(access.maxAge).toBe(config.idleTimeoutSeconds);
      const claims = decodeJwt(access.value);
      expect(claims.exp! - claims.iat!).toBe(config.ttlSeconds);
      const principal = await readSession(access.value, config);
      expect(principal.sid).toBe(sid);
      expect(principal.expiresAt.getTime()).toBe(claims.exp! * 1000);
      const rotated = cookies["hibernator_refresh /api/auth"].value;
      expect(rotated).not.toBe(refreshToken);
      expect(rotated.startsWith(`${sid}.`)).toBe(true);
      expect(cookies["hibernator_session_hint /"].value).toBe("1");
    });

    it("redirects to returnTo and clears the hint when the token is invalid", async () => {
      const { sid } = await signedInSession();
      const response = await GET(get("/plans", `${sid}.${"A".repeat(43)}`));
      expect(response.status).toBe(302);
      expect(response.headers.get("location")).toBe(`${PUBLIC_ORIGIN}/plans`);
      const cookies = parseSetCookies(response);
      expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
      expectRefreshCleared(cookies);
      expect(cookieNames(response)).not.toContain("hibernator_token");
    });

    it("clears the hint and redirects when there is no refresh cookie", async () => {
      const response = await GET(get("/plans"));
      expect(response.status).toBe(302);
      expect(parseSetCookies(response)["hibernator_session_hint /"].maxAge).toBe(0);
    });

    it.each([
      "https://evil.example.test/steal",
      "//evil.example.test",
      "/\\evil.example.test",
      "javascript:alert(1)",
    ])("neutralises the off-site returnTo %s", async (returnTo) => {
      const { refreshToken } = await signedInSession();
      const ok = await GET(get(returnTo, refreshToken));
      expect(ok.headers.get("location")).toBe(`${PUBLIC_ORIGIN}/`);
      const failed = await GET(get(returnTo));
      expect(failed.headers.get("location")).toBe(`${PUBLIC_ORIGIN}/`);
    });

    it("redirects to / when returnTo is absent", async () => {
      const response = await GET(get(null));
      expect(response.headers.get("location")).toBe(`${PUBLIC_ORIGIN}/`);
    });

    it("works after a cross-site navigation, with no Origin check", async () => {
      const { refreshToken } = await signedInSession();
      const request = new NextRequest(`${PUBLIC_ORIGIN}/api/auth/refresh?returnTo=%2Fplans`, {
        headers: {
          cookie: `hibernator_refresh=${refreshToken}`,
          "sec-fetch-site": "cross-site",
          "sec-fetch-mode": "navigate",
          origin: "https://chat.example.test",
        },
      });
      expect((await GET(request)).status).toBe(302);
    });

    it.each([
      ["no-cors", { "sec-fetch-site": "cross-site", "sec-fetch-mode": "no-cors" }],
      ["cors", { "sec-fetch-site": "cross-site", "sec-fetch-mode": "cors" }],
      ["omitted sec-fetch-mode", { "sec-fetch-site": "cross-site" }],
    ])("rejects a cross-site non-navigation request (%s) with 403 without clearing cookies or touching the session", async (_label, headers) => {
      const { refreshToken } = await signedInSession();
      // Browser withholds SameSite=Lax cookies on cross-site subresource loads (e.g. <img>);
      // rejecting before refreshSession ensures no Set-Cookie clears the user's cookies.
      const withoutCookie = new NextRequest(`${PUBLIC_ORIGIN}/api/auth/refresh?returnTo=%2Fplans`, {
        headers,
      });
      const response = await GET(withoutCookie);
      expect(response.status).toBe(403);
      await expect(response.json()).resolves.toMatchObject({ code: "forbidden" });
      expect(cookieNames(response)).toEqual([]);

      // Even if a cookie header is attached, it is rejected before touching the store.
      const withCookie = new NextRequest(`${PUBLIC_ORIGIN}/api/auth/refresh?returnTo=%2Fplans`, {
        headers: { ...headers, cookie: `hibernator_refresh=${refreshToken}` },
      });
      const responseWithCookie = await GET(withCookie);
      expect(responseWithCookie.status).toBe(403);
      await expect(responseWithCookie.json()).resolves.toMatchObject({ code: "forbidden" });
      expect(cookieNames(responseWithCookie)).toEqual([]);

      // The session remains intact and usable on a legitimate refresh.
      expect((await POST(post({}, refreshToken))).status).toBe(200);
    });

    it("clears the hint and redirects to returnTo on a store outage in best-effort mode so the user can sign in with fallback", async () => {
      const { refreshToken } = await signedInSession();
      holder.store = unavailableStore();
      const response = await GET(get("/plans", refreshToken));
      expect(response.status).toBe(302);
      expect(response.headers.get("location")).toBe(`${PUBLIC_ORIGIN}/plans`);
      const cookies = parseSetCookies(response);
      expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
      expectRefreshCleared(cookies);
    });

    it("answers 503 rather than redirecting on a store outage when BFF_ENFORCE_SERVER_SESSION=true", async () => {
      refreshModeEnv({ enforce: true });
      const { refreshToken } = await signedInSession();
      holder.store = unavailableStore();
      const response = await GET(get("/plans", refreshToken));
      expect(response.status).toBe(503);
      await expect(response.json()).resolves.toMatchObject({ code: "session_store_unavailable" });
      expect(cookieNames(response)).toEqual([]);
    });
  });

  describe("in fixed mode", () => {
    it("answers 404 refresh_disabled", async () => {
      fixedModeEnv();
      const response = await GET(get("/plans"));
      expect(response.status).toBe(404);
      await expect(response.json()).resolves.toMatchObject({ code: "refresh_disabled" });
    });
  });
});
