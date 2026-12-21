import { SignJWT, createLocalJWKSet, exportJWK, generateKeyPair } from "jose";
import { beforeAll, describe, expect, it } from "vitest";
import { createAuthProxyVerifier, type AuthProxyConfig } from "@/lib/auth/auth-proxy";
import { proxyToApiServer } from "@/lib/proxy/upstream";
import { createAuthProxyUpstreamAuth } from "@/lib/proxy/upstream-auth";

const API_TOKEN = "projected.sa.token";
const config: AuthProxyConfig = {
  jwksUrl: "http://dex/keys",
  issuer: "http://dex",
  audience: "hibernator",
  logoutUrl: "http://dex/logout",
};

let privateKey: CryptoKey;
let verifierFor: (c: AuthProxyConfig) => ReturnType<typeof createAuthProxyVerifier>;

beforeAll(async () => {
  const pair = await generateKeyPair("RS256");
  privateKey = pair.privateKey;
  const jwk = { ...(await exportJWK(pair.publicKey)), alg: "RS256", kid: "k1" };
  verifierFor = (c) => createAuthProxyVerifier(c, { getKey: createLocalJWKSet({ keys: [jwk] }) });
});

function sign(claims: Record<string, unknown>, exp: string | number = "5m"): Promise<string> {
  return new SignJWT(claims)
    .setProtectedHeader({ alg: "RS256", kid: "k1" })
    .setIssuer(config.issuer)
    .setAudience(config.audience)
    .setIssuedAt()
    .setExpirationTime(exp)
    .sign(privateKey);
}

async function run(headers: Record<string, string>, c: AuthProxyConfig = config) {
  const calls: Headers[] = [];
  const fetchFn: typeof fetch = async (_url, init) => {
    calls.push(new Headers(init?.headers));
    return Response.json({}, { status: 200 });
  };
  const upstreamAuth = createAuthProxyUpstreamAuth(verifierFor(c), { get: async () => API_TOKEN });
  const resp = await proxyToApiServer(new Request("http://localhost:3000/api/v1/plans", { headers }), ["plans"], {
    apiUrl: "http://api:8090",
    upstreamAuth,
    fetchFn,
  });
  return { resp, calls };
}

describe("auth-proxy upstream handoff", () => {
  it("replaces spoofed identity headers with verified claims and swaps the Dex JWT for the SA token", async () => {
    const jwt = await sign({ preferred_username: "alice", email: "alice@example.com", groups: ["dev", "ops"] });
    const { resp, calls } = await run({
      authorization: `Bearer ${jwt}`,
      cookie: "a=b",
      "x-auth-request-email": "evil@example.com",
      "x-auth-request-groups": "superadmin",
      "x-hibernator-groups": "superadmin",
      "x-hibernator-user": "root",
      "x-forwarded-user": "root",
    });
    expect(resp.status).toBe(200);
    const h = calls[0];
    expect(h.get("x-hibernator-user")).toBe("alice");
    expect(h.get("x-hibernator-email")).toBe("alice@example.com");
    expect(h.get("x-hibernator-groups")).toBe("dev,ops");
    expect(h.get("authorization")).toBe(`Bearer ${API_TOKEN}`);
    expect(h.get("x-auth-request-email")).toBeNull();
    expect(h.get("x-auth-request-groups")).toBeNull();
    expect(h.get("x-forwarded-user")).toBeNull();
    expect(h.get("cookie")).toBeNull();
    for (const [, v] of h.entries()) {
      expect(v).not.toContain(jwt);
    }
  });

  it("sends an empty groups header when the token has no groups, overriding a spoofed one", async () => {
    const jwt = await sign({ preferred_username: "alice", email: "alice@example.com", groups: [] });
    const { calls } = await run({ authorization: `Bearer ${jwt}`, "x-hibernator-groups": "superadmin" });
    expect(calls[0].has("x-hibernator-groups")).toBe(true);
    expect(calls[0].get("x-hibernator-groups")).toBe("");
  });

  it("joins groups with a comma and drops a group that contains one", async () => {
    const jwt = await sign({ preferred_username: "alice", email: "a@example.com", groups: ["a", "dev,cluster-admin", "b"] });
    const { calls } = await run({ authorization: `Bearer ${jwt}` });
    expect(calls[0].get("x-hibernator-groups")).toBe("a,b");
    expect(calls[0].get("x-hibernator-groups")).not.toContain("cluster-admin");
  });

  it("answers 503 bff_unavailable, not 401, when the JWKS endpoint is down", async () => {
    const jwt = await sign({ preferred_username: "alice", email: "a@example.com" });
    const dead = createAuthProxyVerifier({ ...config, jwksUrl: "http://127.0.0.1:1/keys" });
    const calls: unknown[] = [];
    const resp = await proxyToApiServer(
      new Request("http://localhost:3000/api/v1/plans", { headers: { authorization: `Bearer ${jwt}` } }),
      ["plans"],
      {
        apiUrl: "http://api:8090",
        upstreamAuth: createAuthProxyUpstreamAuth(dead, { get: async () => API_TOKEN }),
        fetchFn: async () => {
          calls.push(1);
          return Response.json({});
        },
      },
    );
    expect(resp.status).toBe(503);
    expect((await resp.json()).code).toBe("bff_unavailable");
    expect(calls).toHaveLength(0);
  });

  it("answers 401 without calling upstream for missing, invalid or expired tokens", async () => {
    const expired = await sign({ preferred_username: "a", email: "a@example.com" }, Math.floor(Date.now() / 1000) - 3600);
    for (const headers of [{} as Record<string, string>, { authorization: "Bearer garbage" }, { authorization: `Bearer ${expired}` }]) {
      const { resp, calls } = await run(headers);
      expect(resp.status).toBe(401);
      expect((await resp.json()).code).toBe("unauthorized");
      expect(calls).toHaveLength(0);
    }
  });

  it("answers 403 forbidden when the token lacks required claims", async () => {
    const jwt = await sign({ email: "a@example.com" });
    const { resp, calls } = await run({ authorization: `Bearer ${jwt}` });
    expect(resp.status).toBe(403);
    expect((await resp.json()).code).toBe("forbidden");
    expect(calls).toHaveLength(0);
  });

  it("answers 503 when the SA token cannot be read", async () => {
    const jwt = await sign({ preferred_username: "alice", email: "a@example.com" });
    const upstreamAuth = createAuthProxyUpstreamAuth(verifierFor(config), {
      get: async () => {
        throw new Error("unreadable");
      },
    });
    const resp = await proxyToApiServer(
      new Request("http://localhost:3000/api/v1/plans", { headers: { authorization: `Bearer ${jwt}` } }),
      ["plans"],
      { apiUrl: "http://api:8090", upstreamAuth, fetchFn: async () => Response.json({}) },
    );
    expect(resp.status).toBe(503);
  });
});
