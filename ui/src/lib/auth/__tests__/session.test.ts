import { describe, expect, it } from "vitest";
import { SignJWT } from "jose";
import {
  loadSessionConfig,
  issueSession,
  readSession,
  readSessionIgnoringExpiry,
  refreshEnabled,
} from "@/lib/auth/session";

const SECRET = "s".repeat(32);
const VALKEY = "redis://valkey.example:6379";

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

describe("loadSessionConfig refresh mode", () => {
  const refreshEnv = { BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: VALKEY };

  it("defaults to a 5 minute access cookie, 1 day idle timeout, 7 day cap and best-effort Valkey", () => {
    const config = loadSessionConfig(refreshEnv);
    expect(config.ttlSeconds).toBe(300);
    expect(config.fallbackTtlSeconds).toBe(900);
    expect(config.idleTimeoutSeconds).toBe(86400);
    expect(config.maxAgeSeconds).toBe(604800);
    expect(config.valkeyAddr).toBe(VALKEY);
    expect(config.enforceServerSession).toBe(false);
    expect(refreshEnabled(config)).toBe(true);
  });

  it("keeps the 15 minute access cookie when no Valkey address is set", () => {
    for (const env of [
      { BFF_SESSION_SECRET: SECRET },
      { BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: "" },
      { BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: "   " },
    ]) {
      const config = loadSessionConfig(env);
      expect(config.ttlSeconds).toBe(900);
      expect(config.fallbackTtlSeconds).toBe(900);
      expect(config.valkeyAddr).toBeUndefined();
      expect(config.enforceServerSession).toBe(false);
      expect(refreshEnabled(config)).toBe(false);
    }
  });

  it("reads the access, idle, cap and enforce-server-session settings", () => {
    const config = loadSessionConfig({
      ...refreshEnv,
      BFF_SESSION_TTL_SECONDS: "120",
      BFF_SESSION_IDLE_TIMEOUT_SECONDS: "600",
      BFF_SESSION_MAX_AGE_SECONDS: "3600",
      BFF_ENFORCE_SERVER_SESSION: "true",
    });
    expect(config.ttlSeconds).toBe(120);
    expect(config.fallbackTtlSeconds).toBe(120);
    expect(config.idleTimeoutSeconds).toBe(600);
    expect(config.maxAgeSeconds).toBe(3600);
    expect(config.enforceServerSession).toBe(true);
  });

  it("accepts the upper bounds (1 day TTL, 30 day cap) and equal neighbours", () => {
    const config = loadSessionConfig({
      ...refreshEnv,
      BFF_SESSION_TTL_SECONDS: "86400",
      BFF_SESSION_IDLE_TIMEOUT_SECONDS: "86400",
      BFF_SESSION_MAX_AGE_SECONDS: "2592000",
    });
    expect(config.ttlSeconds).toBe(86400);
    expect(config.idleTimeoutSeconds).toBe(86400);
    expect(config.maxAgeSeconds).toBe(2592000);
  });

  it("rejects an access TTL above 86400 seconds, naming the variable and not its value", () => {
    for (const mode of [{}, { BFF_VALKEY_ADDR: VALKEY }]) {
      const env = { BFF_SESSION_SECRET: SECRET, BFF_SESSION_TTL_SECONDS: "86401", ...mode };
      expect(() => loadSessionConfig(env)).toThrow(/BFF_SESSION_TTL_SECONDS/);
      expect(() => loadSessionConfig(env)).not.toThrow(/86401/);
    }
  });

  it("rejects an absolute cap above 2592000 seconds (30 days)", () => {
    expect(() =>
      loadSessionConfig({
        ...refreshEnv,
        BFF_SESSION_IDLE_TIMEOUT_SECONDS: "86400",
        BFF_SESSION_MAX_AGE_SECONDS: "2592001",
      }),
    ).toThrow(/BFF_SESSION_MAX_AGE_SECONDS/);
  });

  it("rejects unusable idle, cap and BFF_ENFORCE_SERVER_SESSION values", () => {
    for (const bad of ["0", "-5", "abc", "1.5", "1800.5", "600s"]) {
      expect(() => loadSessionConfig({ ...refreshEnv, BFF_SESSION_IDLE_TIMEOUT_SECONDS: bad })).toThrow(
        /BFF_SESSION_IDLE_TIMEOUT_SECONDS/,
      );
      expect(() => loadSessionConfig({ ...refreshEnv, BFF_SESSION_MAX_AGE_SECONDS: bad })).toThrow(
        /BFF_SESSION_MAX_AGE_SECONDS/,
      );
    }
    for (const bad of ["yes", "1", "0", "maybe"]) {
      const env = { ...refreshEnv, BFF_ENFORCE_SERVER_SESSION: bad };
      expect(() => loadSessionConfig(env)).toThrow(/BFF_ENFORCE_SERVER_SESSION/);
      expect(() => loadSessionConfig(env)).not.toThrow(new RegExp(bad));
    }
  });

  it("rejects an idle timeout shorter than the access TTL", () => {
    expect(() =>
      loadSessionConfig({ ...refreshEnv, BFF_SESSION_TTL_SECONDS: "600", BFF_SESSION_IDLE_TIMEOUT_SECONDS: "599" }),
    ).toThrow(/BFF_SESSION_IDLE_TIMEOUT_SECONDS/);
    expect(
      loadSessionConfig({ ...refreshEnv, BFF_SESSION_TTL_SECONDS: "600", BFF_SESSION_IDLE_TIMEOUT_SECONDS: "600" })
        .idleTimeoutSeconds,
    ).toBe(600);
  });

  it("rejects a cap shorter than the idle timeout", () => {
    expect(() =>
      loadSessionConfig({
        ...refreshEnv,
        BFF_SESSION_IDLE_TIMEOUT_SECONDS: "1800",
        BFF_SESSION_MAX_AGE_SECONDS: "1799",
      }),
    ).toThrow(/BFF_SESSION_MAX_AGE_SECONDS/);
  });

  it("rejects a cap shorter than the default 1-day idle timeout when idle is omitted", () => {
    expect(() => loadSessionConfig({ ...refreshEnv, BFF_SESSION_MAX_AGE_SECONDS: "3600" })).toThrow(
      /BFF_SESSION_MAX_AGE_SECONDS/,
    );
  });

  it("reads idle, cap and BFF_ENFORCE_SERVER_SESSION in refresh mode only", () => {
    const config = loadSessionConfig({
      BFF_SESSION_SECRET: SECRET,
      BFF_SESSION_TTL_SECONDS: "3600",
      BFF_SESSION_IDLE_TIMEOUT_SECONDS: "garbage",
      BFF_SESSION_MAX_AGE_SECONDS: "1",
      BFF_ENFORCE_SERVER_SESSION: "notabool",
    });
    expect(config.ttlSeconds).toBe(3600);
    expect(config.enforceServerSession).toBe(false);
    expect(refreshEnabled(config)).toBe(false);
  });
});

describe("loadSessionConfig Valkey address validation", () => {
  it.each([
    "valkey://bff:hunter2@valkey.svc:6379",
    "valkeys://bff:hunter2@valkey.svc:6380",
    "redis://valkey.svc:6379",
    "rediss://u:hunter2@valkey.svc:6380/1",
    "bff:hunter2@valkey.svc:6379",
    "valkey.svc:6379",
  ])("loads %s in refresh mode", (addr) => {
    const config = loadSessionConfig({ BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: addr });
    expect(config.valkeyAddr).toBe(addr);
    expect(refreshEnabled(config)).toBe(true);
  });

  it.each([
    "http://bff:hunter2@badhost.example:6379",
    "valkey://bff:hunter2@badhost.example:notaport",
    "bff:hunter2@badhost.example:99999",
    "valkey://bff:hunter2@badhost.example:6379/notadb",
    "valkey://bff:%E0%A4%A@badhost.example:6379",
    "valkey://",
  ])("rejects %s, naming the variable and never quoting the address", (addr) => {
    let message = "";
    try {
      loadSessionConfig({ BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: addr });
    } catch (e) {
      message = (e as Error).message;
    }
    expect(message).toMatch(/BFF_VALKEY_ADDR/);
    expect(message).not.toContain("hunter2");
    expect(message).not.toContain("badhost");
  });

  it("keeps fixed mode for a blank address", () => {
    for (const addr of ["", "   "]) {
      const config = loadSessionConfig({ BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: addr });
      expect(config.valkeyAddr).toBeUndefined();
      expect(config.ttlSeconds).toBe(900);
    }
  });
});

describe("refreshEnabled", () => {
  it("is true exactly when a Valkey address is set", () => {
    const base = loadSessionConfig({ BFF_SESSION_SECRET: SECRET });
    expect(refreshEnabled(base)).toBe(false);
    expect(refreshEnabled({ ...base, valkeyAddr: "" })).toBe(false);
    expect(refreshEnabled({ ...base, valkeyAddr: VALKEY })).toBe(true);
  });
});

describe("session sid", () => {
  const fixed = loadSessionConfig({ BFF_SESSION_SECRET: SECRET });
  const refresh = loadSessionConfig({ BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: VALKEY });
  const enforced = loadSessionConfig({
    BFF_SESSION_SECRET: SECRET,
    BFF_VALKEY_ADDR: VALKEY,
    BFF_ENFORCE_SERVER_SESSION: "true",
  });

  it("round-trips a sid in refresh mode", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, refresh, "sid-123");
    const principal = await readSession(token, refresh);
    expect(principal.sid).toBe("sid-123");
  });

  it("issues no sid claim when none is given", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, fixed);
    const principal = await readSession(token, fixed);
    expect(principal.sid).toBeUndefined();
    const payload = JSON.parse(Buffer.from(token.split(".")[1], "base64url").toString());
    expect("sid" in payload).toBe(false);
  });

  it("rejects a sid-less token when server sessions are enforced, but accepts it in best-effort and fixed modes", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, fixed);
    await expect(readSession(token, enforced)).rejects.toThrow();
    await expect(readSession(token, refresh)).resolves.toMatchObject({ subject: "github:alice" });
    await expect(readSession(token, fixed)).resolves.toMatchObject({ subject: "github:alice" });
  });

  it("returns the sid in fixed mode when the token carries one", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, fixed, "sid-9");
    await expect(readSession(token, fixed)).resolves.toMatchObject({ sid: "sid-9" });
  });

  it("issues the short access lifetime in refresh mode", async () => {
    const { ttlSeconds } = await issueSession({ subject: "github:alice", groups: [] }, refresh, "sid-1");
    expect(ttlSeconds).toBe(300);
  });
});

describe("readSessionIgnoringExpiry", () => {
  const config = loadSessionConfig({ BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: VALKEY });

  it("accepts an expired token with a good signature", async () => {
    const past = { ...config, now: () => new Date("2026-01-01T00:00:00Z") };
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, past, "sid-7");
    await expect(readSession(token, config)).rejects.toThrow();
    await expect(readSessionIgnoringExpiry(token, config)).resolves.toEqual({
      subject: "github:alice",
      sid: "sid-7",
    });
  });

  it("accepts a live token too", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, config, "sid-8");
    await expect(readSessionIgnoringExpiry(token, config)).resolves.toEqual({
      subject: "github:alice",
      sid: "sid-8",
    });
  });

  it("rejects a bad signature, even on an expired token", async () => {
    const past = { ...config, now: () => new Date("2026-01-01T00:00:00Z") };
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, past, "sid-7");
    const other = loadSessionConfig({ BFF_SESSION_SECRET: "o".repeat(32), BFF_VALKEY_ADDR: VALKEY });
    await expect(readSessionIgnoringExpiry(token, other)).rejects.toThrow();
  });

  it("rejects a token for another audience", async () => {
    const forged = await new SignJWT({ groups: [] })
      .setProtectedHeader({ alg: "HS256" })
      .setSubject("github:admin")
      .setIssuer("hibernator-ui")
      .setAudience("hibernator-api")
      .setIssuedAt(1)
      .setExpirationTime(2)
      .sign(new TextEncoder().encode(SECRET));
    await expect(readSessionIgnoringExpiry(forged, config)).rejects.toThrow();
  });

  it("returns no sid for a token without one", async () => {
    const fixed = loadSessionConfig({ BFF_SESSION_SECRET: SECRET });
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, fixed);
    await expect(readSessionIgnoringExpiry(token, fixed)).resolves.toEqual({ subject: "github:alice" });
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
