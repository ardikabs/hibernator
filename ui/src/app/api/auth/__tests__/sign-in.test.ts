import { decodeJwt } from "jose";
import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { OAUTH_STATE_COOKIE_NAME } from "@/lib/auth/cookies";
import { loadSessionConfig, readSession } from "@/lib/auth/session";
import { createMemorySessionStore, type SessionStore } from "@/lib/auth/session-store";
import { GET as callbackGET } from "../callback/[provider]/route";
import { GET as devLoginGET } from "../login/dev/route";
import { cookieNames, expectRefreshCleared, fixedModeEnv, parseSetCookies, PUBLIC_ORIGIN, refreshModeEnv, unavailableStore } from "./helpers";

const holder = vi.hoisted(() => ({ store: null as SessionStore | null }));

vi.mock("@/lib/auth/session-store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/session-store")>()),
  resolveSessionStore: (config: { valkeyAddr?: string }) => (config.valkeyAddr ? holder.store : null),
}));

vi.mock("@/lib/auth/providers", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/providers")>()),
  loadOAuthConfigFromEnv: () => ({}),
  exchangeCodeForIdentity: async () => ({ subject: "github:alice", email: "alice@example.test", groups: ["org:acme"] }),
}));

function callbackRequest(returnTo = "/plans"): NextRequest {
  const state = JSON.stringify({ state: "s-123", provider: "github", returnTo });
  return new NextRequest(`${PUBLIC_ORIGIN}/api/auth/callback/github?code=c1&state=s-123`, {
    headers: { cookie: `${OAUTH_STATE_COOKIE_NAME}=${encodeURIComponent(state)}` },
  });
}

function callback(request = callbackRequest()) {
  return callbackGET(request, { params: Promise.resolve({ provider: "github" }) });
}

function devLogin() {
  return devLoginGET(new NextRequest(`${PUBLIC_ORIGIN}/api/auth/login/dev?user=github%3Aalice&returnTo=%2Fplans`));
}

beforeEach(() => {
  vi.spyOn(console, "info").mockImplementation(() => {});
  vi.spyOn(console, "warn").mockImplementation(() => {});
  vi.spyOn(console, "error").mockImplementation(() => {});
  vi.stubEnv("BFF_DEV_LOGIN", "true");
  vi.stubEnv("BFF_DEV_LOGIN_USERS", "github:alice=org:acme");
  holder.store = null;
});

afterEach(() => {
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
});

describe.each([
  ["OAuth callback", callback],
  ["dev login", devLogin],
])("%s", (_name, signIn) => {
  describe("in refresh mode", () => {
    beforeEach(() => {
      refreshModeEnv();
      holder.store = createMemorySessionStore();
    });

    it("sets the access, refresh and hint cookies and redirects", async () => {
      const response = await signIn();
      expect(response.status).toBe(302);
      expect(response.headers.get("location")).toBe(`${PUBLIC_ORIGIN}/plans`);

      const cookies = parseSetCookies(response);
      const config = loadSessionConfig();
      const access = cookies["hibernator_token /"];
      expect(access.httpOnly).toBe(true);
      // Cookie Max-Age matches idleTimeoutSeconds so logout can still read sid after JWT expiry,
      // while the JWT exp claim strictly enforces the short access TTL (config.ttlSeconds).
      expect(access.maxAge).toBe(config.idleTimeoutSeconds);
      const claims = decodeJwt(access.value);
      expect(claims.exp! - claims.iat!).toBe(config.ttlSeconds);
      const principal = await readSession(access.value, config);
      expect(principal.subject).toBe("github:alice");
      expect(principal.sid).toBeTruthy();
      expect(principal.expiresAt.getTime()).toBe(claims.exp! * 1000);

      const refresh = cookies["hibernator_refresh /api/auth"];
      expect(refresh.httpOnly).toBe(true);
      expect(refresh.maxAge).toBe(config.idleTimeoutSeconds);
      expect(refresh.value.startsWith(`${principal.sid}.`)).toBe(true);

      expect(refresh.path).toBe("/api/auth");
      // The old route-scoped cookie is expired so the browser never holds two of the same name.
      const legacy = cookies["hibernator_refresh /api/auth/refresh"];
      expect(legacy.value).toBe("");
      expect(legacy.maxAge).toBe(0);
      expect(response.headers.getSetCookie().filter((h) => h.startsWith("hibernator_refresh="))).toHaveLength(2);

      const hint = cookies["hibernator_session_hint /"];
      expect(hint.value).toBe("1");
      expect(hint.httpOnly).toBe(false);
      expect(hint.maxAge).toBe(config.idleTimeoutSeconds);
    });

    it("falls back to a fixed access cookie when the store is unavailable in best-effort mode (default)", async () => {
      holder.store = unavailableStore();
      const response = await signIn();
      expect(response.status).toBe(302);
      expect(response.headers.get("location")).toBe(`${PUBLIC_ORIGIN}/plans`);

      const cookies = parseSetCookies(response);
      const access = cookies["hibernator_token /"];
      expect(access.httpOnly).toBe(true);
      expect(access.maxAge).toBe(900);
      const claims = decodeJwt(access.value);
      expect(claims.exp! - claims.iat!).toBe(900);
      const principal = await readSession(access.value, loadSessionConfig());
      expect(principal.subject).toBe("github:alice");
      expect(principal.sid).toBeUndefined();

      // Any stale refresh and hint cookies from an earlier session are cleared.
      expectRefreshCleared(cookies);
      expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
    });

    it("answers 503 and sets no session cookie when the store is unavailable and BFF_ENFORCE_SERVER_SESSION=true", async () => {
      refreshModeEnv({ enforce: true });
      holder.store = unavailableStore();
      const response = await signIn();
      expect(response.status).toBe(503);
      await expect(response.json()).resolves.toMatchObject({ code: "session_store_unavailable" });
      const names = cookieNames(response);
      expect(names).not.toContain("hibernator_token");
      expect(names).not.toContain("hibernator_refresh");
      expect(names).not.toContain("hibernator_session_hint");
    });
  });

  describe("in fixed mode", () => {
    beforeEach(() => {
      fixedModeEnv();
    });

    it("sets exactly the access cookie, without a sid", async () => {
      const response = await signIn();
      expect(response.status).toBe(302);
      const names = cookieNames(response).filter((name) => name !== OAUTH_STATE_COOKIE_NAME);
      expect(names).toEqual(["hibernator_token"]);

      const access = parseSetCookies(response)["hibernator_token /"];
      expect(access.maxAge).toBe(900);
      const claims = decodeJwt(access.value);
      expect(claims.exp! - claims.iat!).toBe(900);
      const principal = await readSession(access.value, loadSessionConfig());
      expect(principal.sid).toBeUndefined();
    });
  });
});

describe("OAuth callback", () => {
  it("clears the state cookie on a store outage when BFF_ENFORCE_SERVER_SESSION=true", async () => {
    refreshModeEnv({ enforce: true });
    holder.store = unavailableStore();
    const response = await callback();
    expect(response.status).toBe(503);
    expect(parseSetCookies(response)[`${OAUTH_STATE_COOKIE_NAME} /`].maxAge).toBe(0);
  });
});
