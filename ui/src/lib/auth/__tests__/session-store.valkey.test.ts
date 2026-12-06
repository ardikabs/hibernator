import { Redis } from "ioredis";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { createValkeySessionStore, parseValkeyAddr } from "@/lib/auth/session-store";
import { describeSessionStoreContract } from "./session-store-contract";

// Runs against a real Valkey (or Redis) when TEST_VALKEY_ADDR is set, for example
//   docker run --rm -d -p 6390:6379 valkey/valkey:8
//   TEST_VALKEY_ADDR=127.0.0.1:6390 npx vitest run session-store.valkey
const ADDR = process.env.TEST_VALKEY_ADDR;
const enabled = Boolean(ADDR);

function uniquePrefix(): string {
  return `hibernator:ui:test:${Date.now()}-${Math.random().toString(36).slice(2)}:`;
}

const sleep = (seconds: number) => new Promise<void>((resolve) => setTimeout(resolve, seconds * 1000));

describeSessionStoreContract(
  "valkey",
  () => {
    // Use a 1 s grace window so the real-Valkey test finishes quickly without sleeping 15 s.
    const store = createValkeySessionStore({ addr: ADDR ?? "", keyPrefix: uniquePrefix(), graceWindowMs: 1000 });
    return { store, graceWindowSeconds: 1, advance: sleep, close: () => store.close() };
  },
  { skip: !enabled, timeout: 20_000 },
);

describe.skipIf(!enabled)("valkey session record", () => {
  const prefix = uniquePrefix();
  let store: ReturnType<typeof createValkeySessionStore>;
  let raw: Redis;

  // Built in beforeAll: describe bodies run even when the suite is skipped, and
  // without TEST_VALKEY_ADDR there is no address to build from.
  beforeAll(() => {
    store = createValkeySessionStore({ addr: ADDR ?? "", keyPrefix: prefix });
    const parsed = parseValkeyAddr(ADDR ?? "");
    raw = new Redis({
      host: parsed.host,
      port: parsed.port,
      username: parsed.username,
      password: parsed.password,
      db: parsed.db,
      tls: parsed.tls ? {} : undefined,
    });
  });

  afterAll(async () => {
    const keys = await raw.keys(`${prefix}*`);
    if (keys.length > 0) {
      await raw.del(...keys);
    }
    raw.disconnect();
    await store.close();
  });

  it("stores a hash under <prefix>sess:<sid> with the documented fields and no plaintext secret", async () => {
    const { sid, refreshToken } = await store.create(
      { subject: "github:alice", email: "alice@example.com", groups: ["g1", "g2"] },
      { idleSeconds: 1800, maxAgeSeconds: 28800 },
    );
    const secret = refreshToken.split(".")[1];

    const record = await raw.hgetall(`${prefix}sess:${sid}`);

    expect(record.sub).toBe("github:alice");
    expect(record.email).toBe("alice@example.com");
    expect(JSON.parse(record.groups)).toEqual(["g1", "g2"]);
    expect(record.rt).toMatch(/^[0-9a-f]{64}$/);
    expect(Object.values(record)).not.toContain(secret);
    expect(JSON.stringify(record)).not.toContain(secret);

    const serverNow = Number((await raw.time())[0]);
    expect(Math.abs(Number(record.created) - serverNow)).toBeLessThanOrEqual(2);
  });

  it("sets the key TTL to the idle timeout, capped by the time left to the absolute cap", async () => {
    const idle = await store.create({ subject: "a", groups: [] }, { idleSeconds: 1800, maxAgeSeconds: 28800 });
    const idleTtl = await raw.ttl(`${prefix}sess:${idle.sid}`);
    expect(idleTtl).toBeGreaterThan(1790);
    expect(idleTtl).toBeLessThanOrEqual(1800);

    const capped = await store.create({ subject: "b", groups: [] }, { idleSeconds: 1800, maxAgeSeconds: 60 });
    const cappedTtl = await raw.ttl(`${prefix}sess:${capped.sid}`);
    expect(cappedTtl).toBeGreaterThan(0);
    expect(cappedTtl).toBeLessThanOrEqual(60);

    // A refresh with a long idle timeout must still not outlive the cap.
    await store.refresh(capped.refreshToken, { idleSeconds: 1800, maxAgeSeconds: 60 });
    const afterRefresh = await raw.ttl(`${prefix}sess:${capped.sid}`);
    expect(afterRefresh).toBeGreaterThan(0);
    expect(afterRefresh).toBeLessThanOrEqual(60);
  });

  it("leaves the record and its TTL untouched when the secret does not match", async () => {
    const { sid } = await store.create({ subject: "c", groups: [] }, { idleSeconds: 100, maxAgeSeconds: 1000 });
    const before = await raw.pttl(`${prefix}sess:${sid}`);
    await sleep(0.3);

    await store.refresh(`${sid}.${"A".repeat(43)}`, { idleSeconds: 1000, maxAgeSeconds: 1000 });

    const after = await raw.pttl(`${prefix}sess:${sid}`);
    expect(after).toBeLessThan(before);
    expect(await raw.exists(`${prefix}sess:${sid}`)).toBe(1);
  });

  it("never lets the key outlive created + maxAge, even when the cap is shorter than idle", async () => {
    // created is truncated to the second; the expiry must be measured from it.
    for (let i = 0; i < 5; i++) {
      const { sid } = await store.create({ subject: "e", groups: [] }, { idleSeconds: 100, maxAgeSeconds: 2 });
      const key = `${prefix}sess:${sid}`;
      const created = Number(await raw.hget(key, "created"));
      const expiresAtMs = Number(await raw.call("PEXPIRETIME", key));

      expect(expiresAtMs).toBeGreaterThan(0);
      expect(expiresAtMs).toBeLessThanOrEqual(created * 1000 + 2 * 1000);
      await sleep(0.05);
    }
  });

  it("deletes a record that outlived the cap while its key still exists, and refuses the refresh", async () => {
    const times = { idleSeconds: 1000, maxAgeSeconds: 60 };
    const { sid, refreshToken } = await store.create({ subject: "f", groups: [] }, times);
    const key = `${prefix}sess:${sid}`;
    const serverNow = Number((await raw.time())[0]);
    // The idle TTL is still long, but the session is older than the cap.
    await raw.hset(key, "created", String(serverNow - 61));
    expect(await raw.exists(key)).toBe(1);

    expect(await store.refresh(refreshToken, times)).toEqual({ ok: false, reason: "invalid" });

    expect(await raw.exists(key)).toBe(0);
  });

  it("uses the hibernator:ui: prefix by default", async () => {
    const defaultStore = createValkeySessionStore({ addr: ADDR ?? "" });
    const { sid } = await defaultStore.create({ subject: "d", groups: [] }, { idleSeconds: 30, maxAgeSeconds: 60 });
    try {
      expect(await raw.exists(`hibernator:ui:sess:${sid}`)).toBe(1);
    } finally {
      await defaultStore.revoke(sid);
      await defaultStore.close();
    }
    expect(await raw.exists(`hibernator:ui:sess:${sid}`)).toBe(0);
  });
});
