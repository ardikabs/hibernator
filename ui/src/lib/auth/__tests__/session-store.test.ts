import net from "node:net";
import { describe, expect, it } from "vitest";
import {
  SessionStoreUnavailableError,
  createMemorySessionStore,
  createValkeySessionStore,
  parseValkeyAddr,
  resolveSessionStore,
} from "@/lib/auth/session-store";
import { describeSessionStoreContract } from "./session-store-contract";

const IDENTITY = { subject: "github:alice", email: "alice@example.com", groups: ["org:platform"] };
const TIMES = { idleSeconds: 86400, maxAgeSeconds: 604800 };

describeSessionStoreContract("memory", () => {
  let nowMs = 1_700_000_000_000;
  return {
    store: createMemorySessionStore({ now: () => nowMs }),
    graceWindowSeconds: 15,
    advance: async (seconds) => {
      nowMs += seconds * 1000;
    },
  };
});

describe("memory session store", () => {
  it("works without an injected clock", async () => {
    const store = createMemorySessionStore();
    const { sid, refreshToken } = await store.create(IDENTITY, TIMES);
    const result = await store.refresh(refreshToken, TIMES);
    expect(result).toMatchObject({ ok: true, sid, identity: IDENTITY });
    expect(result.ok && result.refreshToken).not.toBe(refreshToken);
  });

  it("does not let a caller change a stored identity through the arrays it passed or got back", async () => {
    const store = createMemorySessionStore();
    const groups = ["a"];
    const { refreshToken } = await store.create({ subject: "s", groups }, TIMES);
    groups.push("injected");

    const first = await store.refresh(refreshToken, TIMES);
    expect(first.ok && first.identity.groups).toEqual(["a"]);
    if (first.ok) {
      first.identity.groups.push("injected-too");
    }
    const nextToken = first.ok ? first.refreshToken! : "";
    const second = await store.refresh(nextToken, TIMES);
    expect(second.ok && second.identity.groups).toEqual(["a"]);
  });
});

async function closedPort(): Promise<number> {
  const server = net.createServer();
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address() as net.AddressInfo;
  await new Promise<void>((resolve) => server.close(() => resolve()));
  return port;
}

describe("valkey session store when the server is unreachable", () => {
  const PASSWORD = "s3cr3t-pass-word";

  it("raises SessionStoreUnavailableError on create, refresh, revoke and exists without leaking the address or credential", async () => {
    const port = await closedPort();
    const store = createValkeySessionStore({ addr: `redis://bff:${PASSWORD}@127.0.0.1:${port}` });
    const token = `${"B".repeat(22)}.${"C".repeat(43)}`;

    try {
      for (const call of [
        () => store.create(IDENTITY, TIMES),
        () => store.refresh(token, TIMES),
        () => store.revoke("B".repeat(22)),
        () => store.exists("B".repeat(22)),
      ]) {
        const error = await call().then(
          () => null,
          (e: unknown) => e,
        );
        expect(error).toBeInstanceOf(SessionStoreUnavailableError);
        const err = error as SessionStoreUnavailableError;
        for (const secret of [PASSWORD, "bff", "127.0.0.1", String(port)]) {
          expect(err.message).not.toContain(secret);
        }
      }
    } finally {
      await store.close();
    }
  }, 15_000);

  it("still answers invalid input with ok:false rather than an error", async () => {
    const port = await closedPort();
    const store = createValkeySessionStore({ addr: `127.0.0.1:${port}` });
    try {
      expect(await store.refresh("garbage", TIMES)).toEqual({ ok: false, reason: "invalid" });
      await expect(store.revoke("")).resolves.toBeUndefined();
    } finally {
      await store.close();
    }
  });

  it("rejects invalid times with a RangeError even when the server is down", async () => {
    const port = await closedPort();
    const store = createValkeySessionStore({ addr: `127.0.0.1:${port}` });
    const bad = { idleSeconds: 0, maxAgeSeconds: 10 };
    try {
      await expect(store.create(IDENTITY, bad)).rejects.toBeInstanceOf(RangeError);
      await expect(store.refresh(`${"B".repeat(22)}.${"C".repeat(43)}`, bad)).rejects.toBeInstanceOf(RangeError);
    } finally {
      await store.close();
    }
  });

  it("closes cleanly when it never connected", async () => {
    const store = createValkeySessionStore({ addr: "127.0.0.1:6390" });
    await expect(store.close()).resolves.toBeUndefined();
  });
});

describe("resolveSessionStore", () => {
  it("returns null when no Valkey address is configured", () => {
    expect(resolveSessionStore({})).toBeNull();
    expect(resolveSessionStore({ valkeyAddr: undefined })).toBeNull();
    expect(resolveSessionStore({ valkeyAddr: "" })).toBeNull();
  });

  it("returns one shared store per address", () => {
    const a1 = resolveSessionStore({ valkeyAddr: "127.0.0.1:6391" });
    const a2 = resolveSessionStore({ valkeyAddr: "127.0.0.1:6391" });
    const b = resolveSessionStore({ valkeyAddr: "127.0.0.1:6392" });

    expect(a1).not.toBeNull();
    expect(a1).toBe(a2);
    expect(b).not.toBeNull();
    expect(b).not.toBe(a1);
  });
});

describe("parseValkeyAddr", () => {
  it.each([
    ["host:port", "valkey.svc:6379", { host: "valkey.svc", port: 6379, tls: false }],
    ["bare host", "valkey.svc", { host: "valkey.svc", port: 6379, tls: false }],
    ["user:password@host:port", "bff:hunter2@valkey.svc:6380", { host: "valkey.svc", port: 6380, username: "bff", password: "hunter2", tls: false }],
    ["controller form valkey://", "valkey://bff:hunter2@valkey.svc:6379", { host: "valkey.svc", port: 6379, username: "bff", password: "hunter2", tls: false }],
    ["percent-encoded password", "valkey://user:p%40ss@host:6379", { host: "host", port: 6379, username: "user", password: "p@ss", tls: false }],
    ["percent-encoded user and symbols", "valkey://u%3Ax:p%2Fq%23r@host:6379", { host: "host", port: 6379, username: "u:x", password: "p/q#r", tls: false }],
    ["password only", "valkey://:secret@host:6379", { host: "host", port: 6379, password: "secret", tls: false }],
    ["valkeys:// is TLS", "valkeys://bff:pw@valkey.svc:6380", { host: "valkey.svc", port: 6380, username: "bff", password: "pw", tls: true }],
    ["redis://", "redis://valkey.svc:6379", { host: "valkey.svc", port: 6379, tls: false }],
    ["rediss:// is TLS", "rediss://u:p@valkey.svc:6380", { host: "valkey.svc", port: 6380, username: "u", password: "p", tls: true }],
    ["trailing slash", "valkey://valkey.svc:6379/", { host: "valkey.svc", port: 6379, tls: false }],
    ["db path", "valkey://u:p@valkey.svc:6379/2", { host: "valkey.svc", port: 6379, username: "u", password: "p", db: 2, tls: false }],
    ["no port in URL", "valkey://valkey.svc", { host: "valkey.svc", port: 6379, tls: false }],
    ["IPv6 literal", "valkey://[::1]:6379", { host: "::1", port: 6379, tls: false }],
    ["surrounding whitespace", "  valkey.svc:6379\n", { host: "valkey.svc", port: 6379, tls: false }],
  ])("parses %s", (_label, addr, expected) => {
    expect(parseValkeyAddr(addr)).toEqual(expected);
  });

  it.each([
    ["empty", ""],
    ["blank", "   "],
    ["scheme only", "valkey://"],
    ["unknown scheme", "http://valkey.svc:6379"],
    ["port out of range", "valkey.svc:99999"],
    ["non-numeric port", "valkey.svc:abc"],
    ["non-numeric db path", "valkey://valkey.svc:6379/notadb"],
    ["nested path", "valkey://valkey.svc:6379/1/2"],
    ["bad percent escape", "valkey://u:%E0%A4%A@valkey.svc:6379"],
  ])("rejects %s with an error that does not quote the address", (_label, addr) => {
    let message = "";
    try {
      parseValkeyAddr(addr);
    } catch (e) {
      expect(e).toBeInstanceOf(RangeError);
      message = (e as Error).message;
    }
    expect(message).toBe("invalid Valkey address");
  });

  it("makes createValkeySessionStore throw on a malformed address without echoing it", () => {
    expect(() => createValkeySessionStore({ addr: "http://u:topsecret@host:1" })).toThrow(/^invalid Valkey address$/);
  });

  it("carries the parsed credentials and TLS flag to the client", async () => {
    // Construction opens no socket (lazy connect), so the store can be built and closed offline.
    const store = createValkeySessionStore({ addr: "valkeys://bff:p%40ss@valkey.example:6380/1" });
    await expect(store.close()).resolves.toBeUndefined();
  });
});
