import { NextRequest } from "next/server";
import { createLocalJWKSet, exportJWK, generateKeyPair, SignJWT, type CryptoKey, type JWK } from "jose";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { issueSession, loadSessionConfig } from "@/lib/auth/session";
import { createMemorySessionStore, SessionStoreUnavailableError, type SessionStore } from "@/lib/auth/session-store";
import { GET } from "../me/route";
import { fixedModeEnv, PUBLIC_ORIGIN, refreshModeEnv } from "./helpers";

const ISSUER = "https://dex.example.com";
const AUDIENCE = "hibernator-ui";

const holder = vi.hoisted(() => ({ getKey: null as unknown, store: null as unknown }));

vi.mock("@/lib/auth/session-store", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/session-store")>()),
  resolveSessionStore: (config: { valkeyAddr?: string }) => (config.valkeyAddr ? (holder.store as SessionStore | null) : null),
}));

// Real verifier with a local key set instead of a remote JWKS fetch.
vi.mock("@/lib/auth/auth-proxy", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/auth/auth-proxy")>();
  return {
    ...actual,
    resolveAuthProxyVerifier: (env: NodeJS.ProcessEnv = process.env) => {
      const config = actual.loadAuthProxyConfig(env);
      return config
        ? actual.createAuthProxyVerifier(config, { getKey: holder.getKey as never })
        : null;
    },
  };
});

let privateKey: CryptoKey;

beforeAll(async () => {
  const pair = await generateKeyPair("RS256");
  privateKey = pair.privateKey;
  const jwk: JWK = { ...(await exportJWK(pair.publicKey)), kid: "k1", alg: "RS256", use: "sig" };
  holder.getKey = createLocalJWKSet({ keys: [jwk] });
});

function proxyEnv(): void {
  vi.stubEnv("AUTH_PROXY_ENABLED", "true");
  vi.stubEnv("AUTH_PROXY_JWKS_URL", "https://dex.example.com/keys");
  vi.stubEnv("AUTH_PROXY_JWT_ISSUER", ISSUER);
  vi.stubEnv("AUTH_PROXY_JWT_AUDIENCE", AUDIENCE);
  vi.stubEnv("AUTH_PROXY_LOGOUT_URL", "https://auth.example.com/oauth2/sign_out");
}

async function jwt(claims: Record<string, unknown>, opts: { audience?: string } = {}): Promise<string> {
  return new SignJWT(claims)
    .setProtectedHeader({ alg: "RS256", kid: "k1" })
    .setIssuer(ISSUER)
    .setAudience(opts.audience ?? AUDIENCE)
    .setIssuedAt()
    .setExpirationTime("5m")
    .sign(privateKey);
}

function me(headers: Record<string, string> = {}): NextRequest {
  return new NextRequest(`${PUBLIC_ORIGIN}/api/auth/me`, { headers });
}

beforeEach(() => {
  vi.stubEnv("AUTH_PROXY_ENABLED", "");
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllEnvs();
});

describe("GET /api/auth/me in AuthProxy mode", () => {
  beforeEach(() => {
    proxyEnv();
    vi.spyOn(console, "error").mockImplementation(() => {});
  });

  it("returns the verified claims with no cookie and no Set-Cookie", async () => {
    const token = await jwt({ preferred_username: "alice", email: "alice@example.com", groups: ["a", "b"] });
    const response = await GET(me({ authorization: `Bearer ${token}` }));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ subject: "alice", email: "alice@example.com", groups: ["a", "b"] });
    expect(response.headers.getSetCookie()).toEqual([]);
    expect(response.headers.get("cache-control")).toBe("no-store");
  });

  it("answers 401 without a token", async () => {
    const response = await GET(me());
    expect(response.status).toBe(401);
    expect(await response.json()).toEqual({ code: "unauthorized" });
    expect(response.headers.get("cache-control")).toBe("no-store");
  });

  it("answers 401 for a bad or wrong-audience token", async () => {
    const wrongAudience = await jwt({ preferred_username: "a", email: "a@x.io" }, { audience: "other" });
    for (const authorization of ["Bearer not.a.jwt", `Bearer ${wrongAudience}`]) {
      const response = await GET(me({ authorization }));
      expect(response.status).toBe(401);
      expect(await response.json()).toEqual({ code: "unauthorized" });
    }
  });

  it("answers 503 unavailable, not 401, when the JWKS cannot be fetched", async () => {
    const real = holder.getKey;
    holder.getKey = async () => {
      throw new TypeError("fetch failed");
    };
    try {
      const token = await jwt({ preferred_username: "a", email: "a@x.io" });
      const response = await GET(me({ authorization: `Bearer ${token}` }));
      expect(response.status).toBe(503);
      expect(await response.json()).toEqual({ code: "unavailable", message: "authentication service unavailable" });
      expect(response.headers.get("cache-control")).toBe("no-store");
    } finally {
      holder.getKey = real;
    }
  });

  it("answers 403 for a valid token with no usable identity", async () => {
    const token = await jwt({ email: "a@x.io" });
    const response = await GET(me({ authorization: `Bearer ${token}` }));
    expect(response.status).toBe(403);
    expect(await response.json()).toEqual({ code: "forbidden" });
  });

  it("ignores spoofed identity headers and session cookies", async () => {
    fixedModeEnv();
    const session = await issueSession({ subject: "github:mallory", groups: [] }, loadSessionConfig());
    const response = await GET(
      me({
        "x-auth-request-user": "root",
        "x-auth-request-email": "root@example.com",
        "x-auth-request-groups": "system:masters",
        "x-hibernator-user": "root",
        cookie: `hibernator_token=${session.token}`,
      }),
    );
    expect(response.status).toBe(401);
  });

  it("returns only the verified claims when a valid token comes with spoofed headers and a cookie", async () => {
    fixedModeEnv();
    const stray = await issueSession({ subject: "github:mallory", groups: ["g"] }, loadSessionConfig());
    const token = await jwt({ preferred_username: "alice", email: "alice@example.com", groups: ["team-a"] });
    const response = await GET(
      me({
        authorization: `Bearer ${token}`,
        "x-auth-request-user": "root",
        "x-auth-request-email": "evil@x",
        "x-auth-request-groups": "admin",
        "x-hibernator-user": "root",
        "x-hibernator-groups": "superadmin",
        cookie: `hibernator_token=${stray.token}`,
      }),
    );
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ subject: "alice", email: "alice@example.com", groups: ["team-a"] });
    expect(response.headers.has("set-cookie")).toBe(false);
  });

  it("answers 503 when the proxy configuration is invalid", async () => {
    vi.stubEnv("AUTH_PROXY_JWT_ISSUER", "");
    const response = await GET(me());
    expect(response.status).toBe(503);
    const body = await response.json();
    expect(body).toEqual({ code: "misconfigured", message: "auth proxy is misconfigured" });
    expect(JSON.stringify(body)).not.toMatch(/AUTH_PROXY|https?:/);
  });
});

describe("GET /api/auth/me in legacy mode", () => {
  beforeEach(fixedModeEnv);

  const cookie = (token: string) => ({ cookie: `hibernator_token=${token}` });

  it("returns the full principal shape from the session cookie with no Set-Cookie", async () => {
    const { token } = await issueSession(
      { subject: "github:alice", email: "alice@example.com", groups: ["org:acme"] },
      loadSessionConfig(),
    );
    const response = await GET(me(cookie(token)));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ subject: "github:alice", email: "alice@example.com", groups: ["org:acme"] });
    expect(response.headers.get("cache-control")).toBe("no-store");
    expect(response.headers.getSetCookie()).toEqual([]);
  });

  it("fills email and groups when the session has none", async () => {
    const { token } = await issueSession({ subject: "github:bob", groups: [] }, loadSessionConfig());
    const response = await GET(me(cookie(token)));
    expect(await response.json()).toEqual({ subject: "github:bob", email: "", groups: [] });
  });

  it("answers 401 without a cookie or with a garbage cookie", async () => {
    for (const headers of [{}, cookie("garbage")]) {
      const response = await GET(me(headers));
      expect(response.status).toBe(401);
      expect(await response.json()).toEqual({ code: "unauthorized" });
      expect(response.headers.get("cache-control")).toBe("no-store");
      expect(response.headers.getSetCookie()).toEqual([]);
    }
  });

  it("answers 401 for an expired cookie", async () => {
    const config = loadSessionConfig();
    const past = new Date(Date.now() - 3600 * 1000);
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, { ...config, now: () => past });
    const response = await GET(me(cookie(token)));
    expect(response.status).toBe(401);
    expect(response.headers.getSetCookie()).toEqual([]);
  });

  it("answers 503 when the session configuration is invalid", async () => {
    vi.stubEnv("BFF_SESSION_SECRET", "");
    const response = await GET(me(cookie("anything")));
    expect(response.status).toBe(503);
    expect(await response.json()).toMatchObject({ code: "misconfigured" });
    expect(response.headers.get("cache-control")).toBe("no-store");
  });

  it("answers 401 for a cookie without a session id when server sessions are enforced", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, loadSessionConfig());
    refreshModeEnv({ enforce: true });
    const response = await GET(me(cookie(token)));
    expect(response.status).toBe(401);
    expect(response.headers.getSetCookie()).toEqual([]);
  });

  it("accepts a cookie carrying a session id when server sessions are enforced", async () => {
    refreshModeEnv({ enforce: true });
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, loadSessionConfig(), "sid-1");
    expect((await GET(me(cookie(token)))).status).toBe(200);
  });
});

describe("GET /api/auth/me with server-side sessions enforced", () => {
  const cookie = (token: string) => ({ cookie: `hibernator_token=${token}` });
  const IDENTITY = { subject: "github:alice", email: "alice@example.com", groups: ["org:acme"] };
  let memory: SessionStore;

  async function signedIn() {
    const config = loadSessionConfig();
    const { sid } = await memory.create(IDENTITY, {
      idleSeconds: config.idleTimeoutSeconds,
      maxAgeSeconds: config.maxAgeSeconds,
    });
    const { token } = await issueSession(IDENTITY, config, sid);
    return { sid, token };
  }

  beforeEach(() => {
    memory = createMemorySessionStore();
    holder.store = memory;
    refreshModeEnv({ enforce: true });
  });

  it("returns the full principal for a live sid without touching cookies or the session", async () => {
    const { token } = await signedIn();
    const exists = vi.spyOn(memory, "exists");
    const refresh = vi.spyOn(memory, "refresh");
    const response = await GET(me(cookie(token)));
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual(IDENTITY);
    expect(response.headers.getSetCookie()).toEqual([]);
    expect(exists).toHaveBeenCalledTimes(1);
    expect(refresh).not.toHaveBeenCalled();
  });

  it("answers 401 when the sid was revoked while the access token is still valid", async () => {
    const { sid, token } = await signedIn();
    await memory.revoke(sid);
    const response = await GET(me(cookie(token)));
    expect(response.status).toBe(401);
    expect(await response.json()).toEqual({ code: "unauthorized" });
    expect(response.headers.get("cache-control")).toBe("no-store");
    expect(response.headers.getSetCookie()).toEqual([]);
  });

  it("answers 503 and no cookie when the store is down", async () => {
    const { token } = await signedIn();
    vi.spyOn(memory, "exists").mockRejectedValue(new SessionStoreUnavailableError());
    const response = await GET(me(cookie(token)));
    expect(response.status).toBe(503);
    expect(await response.json()).toMatchObject({ code: "session_store_unavailable" });
    expect(response.headers.getSetCookie()).toEqual([]);
  });

  it("does not consult the store when server sessions are not enforced", async () => {
    refreshModeEnv({ enforce: false });
    const { sid, token } = await signedIn();
    await memory.revoke(sid);
    const exists = vi.spyOn(memory, "exists");
    const response = await GET(me(cookie(token)));
    expect(response.status).toBe(200);
    expect(exists).not.toHaveBeenCalled();
  });
});
