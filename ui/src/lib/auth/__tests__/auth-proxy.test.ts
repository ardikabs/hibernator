import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { SignJWT, exportJWK, generateKeyPair, createLocalJWKSet, type JWK, type CryptoKey } from "jose";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import {
  AuthProxyAuthError,
  AuthProxyConfigError,
  AuthProxyUnavailableError,
  authProxyEnabled,
  createAuthProxyVerifier,
  loadAuthProxyConfig,
  resolveAuthProxyVerifier,
  type AuthProxyConfig,
} from "@/lib/auth/auth-proxy";

const ISSUER = "https://dex.example.com";
const AUDIENCE = "hibernator-ui";

const baseEnv: NodeJS.ProcessEnv = {
  NODE_ENV: "test",
  AUTH_PROXY_ENABLED: "true",
  AUTH_PROXY_JWKS_URL: "https://dex.example.com/keys",
  AUTH_PROXY_JWT_ISSUER: ISSUER,
  AUTH_PROXY_JWT_AUDIENCE: AUDIENCE,
  AUTH_PROXY_LOGOUT_URL: "https://auth.example.com/oauth2/sign_out",
};

const config: AuthProxyConfig = {
  jwksUrl: baseEnv.AUTH_PROXY_JWKS_URL!,
  issuer: ISSUER,
  audience: AUDIENCE,
  logoutUrl: baseEnv.AUTH_PROXY_LOGOUT_URL!,
};

afterEach(() => {
  vi.restoreAllMocks();
});

describe("loadAuthProxyConfig", () => {
  it("returns null when disabled or unset", () => {
    expect(loadAuthProxyConfig({ NODE_ENV: "test" })).toBeNull();
    expect(loadAuthProxyConfig({ ...baseEnv, AUTH_PROXY_ENABLED: "false" })).toBeNull();
    expect(authProxyEnabled({ NODE_ENV: "test", AUTH_PROXY_ENABLED: "TRUE" })).toBe(true);
    expect(authProxyEnabled({ NODE_ENV: "test" })).toBe(false);
  });

  it("treats unset, empty and false as disabled and true (any case, trimmed) as enabled", () => {
    for (const v of ["", "false", " FALSE "]) {
      expect(authProxyEnabled({ NODE_ENV: "test", AUTH_PROXY_ENABLED: v })).toBe(false);
      expect(loadAuthProxyConfig({ ...baseEnv, AUTH_PROXY_ENABLED: v })).toBeNull();
    }
    expect(loadAuthProxyConfig({ ...baseEnv, AUTH_PROXY_ENABLED: " TRUE " })).toEqual(config);
  });

  it.each(["1", "yes", "ture"])("fails closed on invalid AUTH_PROXY_ENABLED=%s", (v) => {
    const env = { ...baseEnv, AUTH_PROXY_ENABLED: v };
    expect(authProxyEnabled(env)).toBe(true);
    expect(() => loadAuthProxyConfig(env)).toThrow(AuthProxyConfigError);
    expect(() => loadAuthProxyConfig(env)).toThrow("AUTH_PROXY_ENABLED");
  });

  it("loads a complete config", () => {
    expect(loadAuthProxyConfig(baseEnv)).toEqual(config);
  });

  it.each(["AUTH_PROXY_JWKS_URL", "AUTH_PROXY_JWT_ISSUER", "AUTH_PROXY_JWT_AUDIENCE", "AUTH_PROXY_LOGOUT_URL"])(
    "fails when %s is missing",
    (name) => {
      const env = { ...baseEnv, [name]: "  " };
      expect(() => loadAuthProxyConfig(env)).toThrow(AuthProxyConfigError);
      expect(() => loadAuthProxyConfig(env)).toThrow(name);
    },
  );

  it.each(["AUTH_PROXY_JWKS_URL", "AUTH_PROXY_LOGOUT_URL"])("rejects a bad %s", (name) => {
    expect(() => loadAuthProxyConfig({ ...baseEnv, [name]: "not a url" })).toThrow(name);
    expect(() => loadAuthProxyConfig({ ...baseEnv, [name]: "ftp://x.example.com/a" })).toThrow(name);
    expect(() => loadAuthProxyConfig({ ...baseEnv, [name]: "/relative" })).toThrow(name);
  });

  it("ignores a leftover AUTH_PROXY_GROUPS_DELIMITER", () => {
    expect(loadAuthProxyConfig({ ...baseEnv, AUTH_PROXY_GROUPS_DELIMITER: ";" })).toEqual(config);
  });

  it("warns once when legacy OAuth providers are also configured", async () => {
    vi.resetModules();
    const mod = await import("@/lib/auth/auth-proxy");
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const env = { ...baseEnv, GITHUB_CLIENT_ID: "id", GITHUB_CLIENT_SECRET: "super-secret" };
    expect(mod.loadAuthProxyConfig(env)).not.toBeNull();
    mod.loadAuthProxyConfig(env);
    expect(warn).toHaveBeenCalledTimes(1);
    expect(String(warn.mock.calls[0][0])).not.toContain("super-secret");
  });

  it("does not warn without legacy providers", async () => {
    vi.resetModules();
    const mod = await import("@/lib/auth/auth-proxy");
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    mod.loadAuthProxyConfig(baseEnv);
    expect(warn).not.toHaveBeenCalled();
  });
});

describe("resolveAuthProxyVerifier", () => {
  it("returns null when disabled and caches by config", () => {
    expect(resolveAuthProxyVerifier({ NODE_ENV: "test" })).toBeNull();
    const a = resolveAuthProxyVerifier(baseEnv);
    expect(a).not.toBeNull();
    expect(resolveAuthProxyVerifier({ ...baseEnv })).toBe(a);
    expect(resolveAuthProxyVerifier({ ...baseEnv, AUTH_PROXY_JWT_AUDIENCE: "other" })).not.toBe(a);
  });
});

describe("verify", () => {
  let privateKey: CryptoKey;
  let jwk: JWK;
  let verifier: ReturnType<typeof createAuthProxyVerifier>;

  beforeAll(async () => {
    const pair = await generateKeyPair("RS256");
    privateKey = pair.privateKey as CryptoKey;
    jwk = { ...(await exportJWK(pair.publicKey)), kid: "k1", alg: "RS256", use: "sig" };
    verifier = createAuthProxyVerifier(config, { getKey: createLocalJWKSet({ keys: [jwk] }) });
  });

  async function sign(
    claims: Record<string, unknown>,
    over: { iss?: string; aud?: string; exp?: string | number; nbf?: string | number; key?: CryptoKey } = {},
  ): Promise<string> {
    const jwt = new SignJWT({ preferred_username: "alice", email: "alice@example.com", ...claims })
      .setProtectedHeader({ alg: "RS256", kid: "k1" })
      .setIssuer(over.iss ?? ISSUER)
      .setAudience(over.aud ?? AUDIENCE)
      .setIssuedAt()
      .setExpirationTime(over.exp ?? "5m");
    if (over.nbf !== undefined) {
      jwt.setNotBefore(over.nbf);
    }
    return jwt.sign(over.key ?? privateKey);
  }

  const bearer = (token: string) => new Headers({ authorization: `Bearer ${token}` });

  async function expectStatus(headers: Headers, status: 401 | 403) {
    const err = await verifier.verify(headers).catch((e) => e);
    expect(err).toBeInstanceOf(AuthProxyAuthError);
    expect((err as AuthProxyAuthError).status).toBe(status);
  }

  it("returns the principal for a valid token", async () => {
    const token = await sign({ groups: ["dev", "ops"] });
    await expect(verifier.verify(bearer(token))).resolves.toEqual({
      subject: "alice",
      email: "alice@example.com",
      groups: ["dev", "ops"],
    });
  });

  it("accepts an audience array containing the configured value", async () => {
    const token = await new SignJWT({ preferred_username: "a", email: "a@b.c" })
      .setProtectedHeader({ alg: "RS256", kid: "k1" })
      .setIssuer(ISSUER)
      .setAudience(["x", AUDIENCE])
      .setExpirationTime("5m")
      .sign(privateKey);
    await expect(verifier.verify(bearer(token))).resolves.toMatchObject({ subject: "a" });
  });

  it("uses the injected clock", async () => {
    const token = await sign({}, { exp: Math.floor(Date.now() / 1000) + 60 });
    const late = createAuthProxyVerifier(config, {
      getKey: createLocalJWKSet({ keys: [jwk] }),
      now: () => Date.now() + 3600_000,
    });
    await expect(late.verify(bearer(token))).rejects.toMatchObject({ status: 401 });
  });

  it("omitted or empty groups yield []", async () => {
    await expect(verifier.verify(bearer(await sign({})))).resolves.toMatchObject({ groups: [] });
    await expect(verifier.verify(bearer(await sign({ groups: [] })))).resolves.toMatchObject({ groups: [] });
  });

  it("rejects a bad signature", async () => {
    const other = await generateKeyPair("RS256");
    await expectStatus(bearer(await sign({}, { key: other.privateKey as CryptoKey })), 401);
  });

  it("rejects expired, wrong issuer, wrong audience and future nbf", async () => {
    const now = Math.floor(Date.now() / 1000);
    await expectStatus(bearer(await sign({}, { exp: now - 120 })), 401);
    await expectStatus(bearer(await sign({}, { iss: "https://evil.example.com" })), 401);
    await expectStatus(bearer(await sign({}, { aud: "someone-else" })), 401);
    await expectStatus(bearer(await sign({}, { nbf: now + 600 })), 401);
  });

  it("rejects alg none and HS256 tokens", async () => {
    const b64 = (o: unknown) => Buffer.from(JSON.stringify(o)).toString("base64url");
    const payload = {
      iss: ISSUER,
      aud: AUDIENCE,
      exp: Math.floor(Date.now() / 1000) + 300,
      preferred_username: "alice",
      email: "alice@example.com",
    };
    const none = `${b64({ alg: "none", kid: "k1" })}.${b64(payload)}.`;
    await expectStatus(bearer(none), 401);

    const hs = await new SignJWT(payload)
      .setProtectedHeader({ alg: "HS256", kid: "k1" })
      .sign(new TextEncoder().encode("0123456789abcdef0123456789abcdef"));
    await expectStatus(bearer(hs), 401);
  });

  it("answers 403 for a valid token without usable identity", async () => {
    await expectStatus(bearer(await sign({ preferred_username: undefined })), 403);
    await expectStatus(bearer(await sign({ preferred_username: "" })), 403);
    await expectStatus(bearer(await sign({ preferred_username: 42 })), 403);
    await expectStatus(bearer(await sign({ preferred_username: "x".repeat(257) })), 403);
    await expectStatus(bearer(await sign({ preferred_username: "alïce" })), 403);
    await expectStatus(bearer(await sign({ email: undefined })), 403);
    await expectStatus(bearer(await sign({ email: "" })), 403);
    await expectStatus(bearer(await sign({ email: `${"x".repeat(320)}@a.b` })), 403);
  });

  it("rejects a signed token without exp", async () => {
    const token = await new SignJWT({ preferred_username: "alice", email: "alice@example.com" })
      .setProtectedHeader({ alg: "RS256", kid: "k1" })
      .setIssuer(ISSUER)
      .setAudience(AUDIENCE)
      .sign(privateKey);
    await expectStatus(bearer(token), 401);
  });

  it("trims identity claims and drops empty groups", async () => {
    const token = await sign({ preferred_username: "  alice ", email: " alice@example.com ", groups: ["dev", "", "ops"] });
    await expect(verifier.verify(bearer(token))).resolves.toEqual({
      subject: "alice",
      email: "alice@example.com",
      groups: ["dev", "ops"],
    });
  });

  it("rejects a groups claim that is not an array of strings", async () => {
    await expectStatus(bearer(await sign({ groups: "dev" })), 403);
    await expectStatus(bearer(await sign({ groups: ["dev", 1] })), 403);
    await expectStatus(bearer(await sign({ groups: { a: 1 } })), 403);
  });

  describe("unusable groups are dropped, not rejected", () => {
    async function fresh() {
      vi.resetModules();
      const mod = await import("@/lib/auth/auth-proxy");
      return mod.createAuthProxyVerifier(config, { getKey: createLocalJWKSet({ keys: [jwk] }) });
    }

    it("drops non-ASCII, over-long and control-character groups and caps the count", async () => {
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      const v = await fresh();
      const many = Array.from({ length: 250 }, (_, i) => `g${i}`);
      const principal = await v.verify(
        bearer(await sign({ groups: ["dev", "\u958b\u767a", "x".repeat(300), "bad\nvalue", ...many] })),
      );
      expect(principal.subject).toBe("alice");
      expect(principal.groups).toHaveLength(200);
      expect(principal.groups.slice(0, 3)).toEqual(["dev", "g0", "g1"]);
      expect(warn).toHaveBeenCalledTimes(1);
      const message = String(warn.mock.calls[0][0]);
      expect(message).toContain("54 of 254");
      expect(message).not.toContain("dev");
    });

    it("warns at most once per minute", async () => {
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      vi.useFakeTimers({ toFake: ["Date"] });
      try {
        vi.setSystemTime(new Date());
        const v = await fresh();
        const token = await sign({ groups: ["ok", "\u958b\u767a"] });
        await v.verify(bearer(token));
        await v.verify(bearer(token));
        expect(warn).toHaveBeenCalledTimes(1);
        vi.setSystemTime(Date.now() + 61_000);
        await v.verify(bearer(await sign({ groups: ["ok", "\u958b\u767a"] })));
        expect(warn).toHaveBeenCalledTimes(2);
      } finally {
        vi.useRealTimers();
      }
    });

    it("does not warn when every group is usable", async () => {
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      const v = await fresh();
      await expect(v.verify(bearer(await sign({ groups: ["a", "b"] })))).resolves.toMatchObject({ groups: ["a", "b"] });
      expect(warn).not.toHaveBeenCalled();
    });
  });

  it("rejects missing or malformed Authorization headers", async () => {
    await expectStatus(new Headers(), 401);
    await expectStatus(new Headers({ authorization: "Basic abc" }), 401);
    await expectStatus(new Headers({ authorization: "Bearer" }), 401);
    await expectStatus(new Headers({ authorization: "Bearer a b" }), 401);
    await expectStatus(new Headers({ authorization: "Bearer not-a-jwt" }), 401);
  });

  it("ignores X-Auth-Request and X-Hibernator identity headers", async () => {
    const h = new Headers({ "x-auth-request-user": "mallory", "x-hibernator-user": "mallory" });
    await expectStatus(h, 401);
    h.set("authorization", `Bearer ${await sign({})}`);
    await expect(verifier.verify(h)).resolves.toMatchObject({ subject: "alice" });
  });

  it("answers 401 for a token whose kid is not in the key set", async () => {
    const token = await new SignJWT({ preferred_username: "alice", email: "alice@example.com" })
      .setProtectedHeader({ alg: "RS256", kid: "unknown" })
      .setIssuer(ISSUER)
      .setAudience(AUDIENCE)
      .setExpirationTime("5m")
      .sign(privateKey);
    await expectStatus(bearer(token), 401);
  });

  it("reports an unreachable JWKS endpoint as unavailable, not as an invalid token", async () => {
    const dead = createAuthProxyVerifier({ ...config, jwksUrl: "http://127.0.0.1:1/keys" });
    const err = await dead.verify(bearer(await sign({}))).catch((e) => e);
    expect(err).toBeInstanceOf(AuthProxyUnavailableError);
    expect(err).not.toBeInstanceOf(AuthProxyAuthError);
    expect(err.status).toBe(503);
    expect(err.message).not.toContain("127.0.0.1");
  });
});

describe("JWKS key rotation over HTTP", () => {
  let server: Server;

  afterEach(async () => {
    await new Promise((r) => server?.close(r));
  });

  it("refetches the key set when an unknown kid appears", async () => {
    const oldPair = await generateKeyPair("ES256");
    const newPair = await generateKeyPair("ES256");
    const oldJwk = { ...(await exportJWK(oldPair.publicKey)), kid: "old", alg: "ES256", use: "sig" };
    const newJwk = { ...(await exportJWK(newPair.publicKey)), kid: "new", alg: "ES256", use: "sig" };

    let keys: JWK[] = [oldJwk];
    let hits = 0;
    server = createServer((_req, res) => {
      hits++;
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({ keys }));
    });
    await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
    const port = (server.address() as AddressInfo).port;

    const v = createAuthProxyVerifier({ ...config, jwksUrl: `http://127.0.0.1:${port}/keys` }, { jwksCooldownMs: 0 });

    const signWith = (kid: string, key: CryptoKey) =>
      new SignJWT({ preferred_username: "alice", email: "alice@example.com" })
        .setProtectedHeader({ alg: "ES256", kid })
        .setIssuer(ISSUER)
        .setAudience(AUDIENCE)
        .setExpirationTime("5m")
        .sign(key);

    const t1 = await signWith("old", oldPair.privateKey as CryptoKey);
    await expect(v.verify(bearer(t1))).resolves.toMatchObject({ subject: "alice" });
    expect(hits).toBe(1);

    keys = [oldJwk, newJwk];
    const t2 = await signWith("new", newPair.privateKey as CryptoKey);
    await expect(v.verify(bearer(t2))).resolves.toMatchObject({ subject: "alice" });
    expect(hits).toBe(2);

    // Cached key does not refetch.
    await expect(v.verify(bearer(t1))).resolves.toMatchObject({ subject: "alice" });
    expect(hits).toBe(2);
  });

  function bearer(token: string) {
    return new Headers({ authorization: `Bearer ${token}` });
  }

  async function startJwks(respond: (res: import("node:http").ServerResponse) => void): Promise<string> {
    server = createServer((_req, res) => respond(res));
    await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
    return `http://127.0.0.1:${(server.address() as AddressInfo).port}/keys`;
  }

  async function signEs(kid: string, key: CryptoKey) {
    return new SignJWT({ preferred_username: "alice", email: "alice@example.com" })
      .setProtectedHeader({ alg: "ES256", kid })
      .setIssuer(ISSUER)
      .setAudience(AUDIENCE)
      .setExpirationTime("5m")
      .sign(key);
  }

  it("reports a JWKS endpoint answering 500 as unavailable", async () => {
    const pair = await generateKeyPair("ES256");
    const url = await startJwks((res) => {
      res.statusCode = 500;
      res.end("boom");
    });
    const v = createAuthProxyVerifier({ ...config, jwksUrl: url });
    const err = await v.verify(bearer(await signEs("k", pair.privateKey as CryptoKey))).catch((e) => e);
    expect(err).toBeInstanceOf(AuthProxyUnavailableError);
  });

  it("reports an invalid JWKS document as unavailable", async () => {
    const pair = await generateKeyPair("ES256");
    const url = await startJwks((res) => {
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({ nope: true }));
    });
    const v = createAuthProxyVerifier({ ...config, jwksUrl: url });
    const err = await v.verify(bearer(await signEs("k", pair.privateKey as CryptoKey))).catch((e) => e);
    expect(err).toBeInstanceOf(AuthProxyUnavailableError);
  });

  it("keeps verifying with cached keys while the endpoint is down, and answers 401 for a bad signature", async () => {
    const pair = await generateKeyPair("ES256");
    const other = await generateKeyPair("ES256");
    const pub = { ...(await exportJWK(pair.publicKey)), kid: "k", alg: "ES256", use: "sig" };
    const url = await startJwks((res) => {
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({ keys: [pub] }));
    });
    const v = createAuthProxyVerifier({ ...config, jwksUrl: url });
    await expect(v.verify(bearer(await signEs("k", pair.privateKey as CryptoKey)))).resolves.toMatchObject({
      subject: "alice",
    });

    await new Promise((r) => server.close(r));
    await expect(v.verify(bearer(await signEs("k", pair.privateKey as CryptoKey)))).resolves.toMatchObject({
      subject: "alice",
    });
    const bad = await v.verify(bearer(await signEs("k", other.privateKey as CryptoKey))).catch((e) => e);
    expect(bad).toBeInstanceOf(AuthProxyAuthError);
    expect(bad.status).toBe(401);
  });
});
