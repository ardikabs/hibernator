import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { issueSession, loadSessionConfig, type SessionConfig } from "@/lib/auth/session";
import { createMemorySessionStore, type SessionStore } from "@/lib/auth/session-store";
import { POST } from "../logout/route";
import { cookieNames, fixedModeEnv, parseSetCookies, PUBLIC_ORIGIN, refreshModeEnv, unavailableStore } from "./helpers";

const holder = vi.hoisted(() => ({ store: null as SessionStore | null }));

vi.mock("@/lib/auth/session-store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/session-store")>()),
  resolveSessionStore: (config: { valkeyAddr?: string }) => (config.valkeyAddr ? holder.store : null),
}));

const IDENTITY = { subject: "github:alice", groups: ["org:acme"] };

function logout(accessToken?: string): NextRequest {
  return new NextRequest(`${PUBLIC_ORIGIN}/api/auth/logout`, {
    method: "POST",
    headers: accessToken ? { cookie: `hibernator_token=${accessToken}` } : {},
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
    expect(response.status).toBe(204);

    const cookies = parseSetCookies(response);
    expect(cookies["hibernator_token /"].maxAge).toBe(0);
    expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
    expect(cookies["hibernator_refresh /api/auth/refresh"].maxAge).toBe(0);
    expect(await holder.store!.refresh(refreshToken, refreshTimes(config))).toEqual({ ok: false, reason: "invalid" });
  });

  it("still revokes when the access cookie has expired", async () => {
    const config = loadSessionConfig();
    const { sid, refreshToken } = await signIn(config);
    const past = new Date(Date.now() - 3600 * 1000);
    const { token: expired } = await issueSession(IDENTITY, { ...config, now: () => past }, sid);

    const response = await POST(logout(expired));
    expect(response.status).toBe(204);
    expect(await holder.store!.refresh(refreshToken, refreshTimes(config))).toEqual({ ok: false, reason: "invalid" });
  });

  it("answers 204 and clears cookies when there is no access cookie", async () => {
    const response = await POST(logout());
    expect(response.status).toBe(204);
    expect(parseSetCookies(response)["hibernator_token /"].maxAge).toBe(0);
  });

  it("does not revoke on a token with a bad signature", async () => {
    const config = loadSessionConfig();
    const { sid, refreshToken } = await signIn(config);
    const { token } = await issueSession(IDENTITY, { ...config, secret: "another-secret-another-secret-0123456789" }, sid);

    const response = await POST(logout(token));
    expect(response.status).toBe(204);
    expect((await holder.store!.refresh(refreshToken, refreshTimes(config))).ok).toBe(true);
  });

  it("clears the cookies and answers 204 when the revoke fails in best-effort mode (default)", async () => {
    const config = loadSessionConfig();
    const { accessToken } = await signIn(config);
    holder.store = unavailableStore();

    const response = await POST(logout(accessToken));
    expect(response.status).toBe(204);
    const cookies = parseSetCookies(response);
    expect(cookies["hibernator_token /"].maxAge).toBe(0);
    expect(cookies["hibernator_session_hint /"].maxAge).toBe(0);
    expect(cookies["hibernator_refresh /api/auth/refresh"].maxAge).toBe(0);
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
    expect(cookies["hibernator_refresh /api/auth/refresh"].maxAge).toBe(0);
  });
});

describe("POST /api/auth/logout in fixed mode", () => {
  it("clears only the access cookie and answers 204, as before", async () => {
    fixedModeEnv();
    const response = await POST(logout("whatever"));
    expect(response.status).toBe(204);
    expect(cookieNames(response)).toEqual(["hibernator_token"]);
    expect(parseSetCookies(response)["hibernator_token /"].maxAge).toBe(0);
  });

  it("works without any session configuration", async () => {
    vi.stubEnv("BFF_SESSION_SECRET", "");
    vi.stubEnv("BFF_VALKEY_ADDR", "");
    const response = await POST(logout());
    expect(response.status).toBe(204);
    expect(cookieNames(response)).toEqual(["hibernator_token"]);
  });
});
