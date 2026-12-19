import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { GET as callbackGET } from "../callback/[provider]/route";
import { GET as loginGET } from "../login/[provider]/route";
import { GET as devGET } from "../login/dev/route";
import { GET as logoutGET, POST as logoutPOST } from "../logout/route";
import { GET as providersGET } from "../providers/route";
import { GET as refreshGET, POST as refreshPOST } from "../refresh/route";
import { fixedModeEnv, PUBLIC_ORIGIN } from "./helpers";

const LOGOUT_URL = "https://auth.example.com/oauth2/sign_out";

function proxyEnv(): void {
  vi.stubEnv("AUTH_PROXY_ENABLED", "true");
  vi.stubEnv("AUTH_PROXY_JWKS_URL", "https://dex.example.com/keys");
  vi.stubEnv("AUTH_PROXY_JWT_ISSUER", "https://dex.example.com");
  vi.stubEnv("AUTH_PROXY_JWT_AUDIENCE", "hibernator-ui");
  vi.stubEnv("AUTH_PROXY_LOGOUT_URL", LOGOUT_URL);
}

const req = (path: string, method = "GET") => new NextRequest(`${PUBLIC_ORIGIN}${path}`, { method });
const params = { params: Promise.resolve({ provider: "github" }) };

afterEach(() => {
  vi.unstubAllEnvs();
});

describe("AuthProxy mode", () => {
  beforeEach(proxyEnv);

  it("answers 404 on local sign-in, callback and refresh without cookies", async () => {
    const responses = [
      await loginGET(req("/api/auth/login/github"), params),
      await callbackGET(req("/api/auth/callback/github?code=x&state=y"), params),
      await devGET(req("/api/auth/login/dev?user=alice")),
      await refreshGET(req("/api/auth/refresh")),
      await refreshPOST(req("/api/auth/refresh", "POST")),
    ];
    for (const response of responses) {
      expect(response.status).toBe(404);
      expect(await response.json()).toEqual({
        code: "not_found",
        message: "local sign-in is disabled; authentication is delegated to the auth proxy",
      });
      expect(response.headers.getSetCookie()).toEqual([]);
    }
  });

  it("lists no providers", async () => {
    const response = await providersGET();
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ providers: [], mode: "auth-proxy" });
  });

  it("fails the providers probe with 503 when a required proxy setting is invalid", async () => {
    for (const name of ["AUTH_PROXY_JWKS_URL", "AUTH_PROXY_JWT_ISSUER", "AUTH_PROXY_JWT_AUDIENCE", "AUTH_PROXY_LOGOUT_URL"]) {
      vi.stubEnv(name, "");
      const response = await providersGET();
      expect(response.status).toBe(503);
      expect(await response.json()).toMatchObject({ code: "misconfigured" });
      proxyEnv();
    }
  });

  it("redirects GET /logout to the proxy logout URL without touching cookies", async () => {
    const response = await logoutGET(req("/api/auth/logout"));
    expect(response.status).toBe(302);
    expect(response.headers.get("location")).toBe(LOGOUT_URL);
    expect(response.headers.getSetCookie()).toEqual([]);
    expect(response.headers.get("cache-control")).toBe("no-store");
  });

  it.each([
    ["same-origin", LOGOUT_URL],
    ["same-site", LOGOUT_URL],
    ["none", LOGOUT_URL],
    [undefined, LOGOUT_URL],
    ["cross-site", "/"],
  ])("GET /logout with Sec-Fetch-Site %s redirects to %s without touching cookies", async (site, location) => {
    const headers: Record<string, string> = site ? { "sec-fetch-site": site } : {};
    const response = await logoutGET(new NextRequest(`${PUBLIC_ORIGIN}/api/auth/logout`, { headers }));
    expect(response.status).toBe(302);
    expect(response.headers.get("location")).toBe(location);
    expect(response.headers.getSetCookie()).toEqual([]);
    expect(response.headers.get("cache-control")).toBe("no-store");
  });

  it("GET /logout with cross-site under a gateway prefix redirects to the prefixed root", async () => {
    const headers = { "sec-fetch-site": "cross-site", "x-forwarded-prefix": "/hibernator" };
    const response = await logoutGET(new NextRequest(`${PUBLIC_ORIGIN}/api/auth/logout`, { headers }));
    expect(response.headers.get("location")).toBe("/hibernator/");
    expect(response.headers.getSetCookie()).toEqual([]);
  });

  it("POST /logout ignores Sec-Fetch-Site and still returns the logout URL", async () => {
    const response = await logoutPOST(
      new NextRequest(`${PUBLIC_ORIGIN}/api/auth/logout`, { method: "POST", headers: { "sec-fetch-site": "cross-site" } }),
    );
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ redirectUrl: LOGOUT_URL });
    expect(response.headers.getSetCookie()).toEqual([]);
  });

  it("returns the logout URL from POST /logout without touching cookies", async () => {
    const response = await logoutPOST(req("/api/auth/logout", "POST"));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ redirectUrl: LOGOUT_URL });
    expect(response.headers.getSetCookie()).toEqual([]);
  });

  it("answers 503 on logout when the proxy configuration is invalid", async () => {
    vi.stubEnv("AUTH_PROXY_LOGOUT_URL", "");
    expect((await logoutGET(req("/api/auth/logout"))).status).toBe(503);
    expect((await logoutPOST(req("/api/auth/logout", "POST"))).status).toBe(503);
  });
});

describe("legacy mode", () => {
  beforeEach(fixedModeEnv);

  it("does not report a mode on the providers response", async () => {
    expect(await (await providersGET()).json()).not.toHaveProperty("mode");
  });
});
