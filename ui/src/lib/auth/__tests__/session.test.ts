import { describe, expect, it } from "vitest";
import { SignJWT } from "jose";
import { loadSessionConfig, issueSession, readSession } from "@/lib/auth/session";

const SECRET = "s".repeat(32);

describe("loadSessionConfig", () => {
  it("needs a BFF-private session secret and defaults the TTL to 15 minutes", () => {
    const config = loadSessionConfig({ BFF_SESSION_SECRET: SECRET });
    expect(config.secret).toBe(SECRET);
    expect(config.ttlSeconds).toBe(900);
  });

  it("fails closed without a usable secret", () => {
    expect(() => loadSessionConfig({})).toThrow(/BFF_SESSION_SECRET/);
    expect(() => loadSessionConfig({ BFF_SESSION_SECRET: "   " })).toThrow(/BFF_SESSION_SECRET/);
    expect(() => loadSessionConfig({ BFF_SESSION_SECRET: "too-short" })).toThrow(/at least 32/);
  });

  it("reads and validates the session TTL", () => {
    expect(loadSessionConfig({ BFF_SESSION_SECRET: SECRET, BFF_SESSION_TTL_SECONDS: "3600" }).ttlSeconds).toBe(3600);
    for (const bad of ["0", "-5", "abc"]) {
      expect(() => loadSessionConfig({ BFF_SESSION_SECRET: SECRET, BFF_SESSION_TTL_SECONDS: bad })).toThrow(
        /BFF_SESSION_TTL_SECONDS/,
      );
    }
  });
});

describe("session cookies", () => {
  const config = loadSessionConfig({ BFF_SESSION_SECRET: SECRET });

  it("round-trips an identity", async () => {
    const { token, ttlSeconds } = await issueSession(
      { subject: "github:alice", email: "alice@example.com", groups: ["org:acme", "team:acme/dev"] },
      config,
    );
    expect(ttlSeconds).toBe(900);

    const principal = await readSession(token, config);
    expect(principal.subject).toBe("github:alice");
    expect(principal.email).toBe("alice@example.com");
    expect(principal.groups).toEqual(["org:acme", "team:acme/dev"]);
  });

  it("rejects a cookie signed with another secret", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, config);
    const other = loadSessionConfig({ BFF_SESSION_SECRET: "o".repeat(32) });
    await expect(readSession(token, other)).rejects.toThrow();
  });

  it("rejects an expired cookie", async () => {
    const past = loadSessionConfig({ BFF_SESSION_SECRET: SECRET });
    past.now = () => new Date("2026-01-01T00:00:00Z");
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, past);
    await expect(readSession(token, config)).rejects.toThrow();
  });

  it("is not interchangeable with an API-audience JWT signed with the same secret", async () => {
    // Even if the session secret leaked into a token minted for the API audience, the
    // BFF would not accept it as a session, and a session is not an API credential.
    const forged = await new SignJWT({ groups: [] })
      .setProtectedHeader({ alg: "HS256" })
      .setSubject("github:admin")
      .setIssuer("hibernator-ui")
      .setAudience("hibernator-api")
      .setIssuedAt()
      .setExpirationTime("10m")
      .sign(new TextEncoder().encode(SECRET));
    await expect(readSession(forged, config)).rejects.toThrow();
  });

  it("refuses an unsigned (alg none) token", async () => {
    const b64 = (v: object) => Buffer.from(JSON.stringify(v)).toString("base64url");
    const none = `${b64({ alg: "none" })}.${b64({ sub: "github:admin", exp: 4102444800 })}.`;
    await expect(readSession(none, config)).rejects.toThrow();
  });
});
