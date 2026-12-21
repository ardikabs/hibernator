import net from "node:net";
import { createHash, randomBytes, timingSafeEqual } from "node:crypto";
import { Redis } from "ioredis";
import { parseValkeyAddr, type ValkeyAddress } from "@/lib/auth/valkey-addr";

export type SessionIdentity = { subject: string; email?: string; groups: string[] };

// idleSeconds is how long a session survives without a refresh. maxAgeSeconds is
// the absolute cap: no refresh extends a session past created + maxAgeSeconds.
export type SessionTimes = { idleSeconds: number; maxAgeSeconds: number };

export type RefreshResult =
  | { ok: true; sid: string; identity: SessionIdentity; refreshToken?: string }
  | { ok: false; reason: "invalid" | "reused"; sid?: string };

export interface SessionStore {
  create(identity: SessionIdentity, times: SessionTimes): Promise<{ sid: string; refreshToken: string }>;
  // Rotates the refresh token on every use. A concurrent retry of the previous token within the
  // grace window succeeds without rotating (refreshToken omitted so the caller does not overwrite
  // the newer cookie). Replaying an older token revokes the entire session and returns reason:
  // "reused". A never-issued secret returns reason: "invalid" without touching the session. Only
  // an unreachable store throws.
  refresh(refreshToken: string, times: SessionTimes): Promise<RefreshResult>;
  revoke(sid: string): Promise<void>;
  // True only while a live record exists for sid: not revoked, not past its idle or absolute expiry.
  // Read-only: it never slides the expiry. A malformed or unknown sid is false; only an unreachable
  // store throws.
  exists(sid: string): Promise<boolean>;
}

// The message is fixed on purpose: the Valkey address may carry a password, and the
// driver's own errors quote the address.
export class SessionStoreUnavailableError extends Error {
  constructor() {
    super("session store unavailable");
    this.name = "SessionStoreUnavailableError";
  }
}

const SID_PATTERN = /^[A-Za-z0-9_-]{22}$/; // 128 bits, base64url
const SECRET_PATTERN = /^[A-Za-z0-9_-]{43}$/; // 256 bits, base64url
const DEFAULT_KEY_PREFIX = "hibernator:ui:";
export const DEFAULT_ROTATION_GRACE_MS = 15_000;
const MAX_USED_TOKEN_HISTORY = 1024;
const USED_PREFIX_LEN = 32; // 128 bits of SHA-256 hex

// Extracts a syntactically valid sid from a refresh token for logging without ever touching the secret.
export function parseRefreshTokenSid(token: string | undefined): string | undefined {
  if (typeof token !== "string") {
    return undefined;
  }
  const dot = token.indexOf(".");
  if (dot <= 0) {
    return undefined;
  }
  const sid = token.slice(0, dot);
  return SID_PATTERN.test(sid) ? sid : undefined;
}

// A bad duration is a programming or configuration error, not an outage, so it is a
// plain RangeError and never SessionStoreUnavailableError (which routes map to 503).
function assertTimes(times: SessionTimes): void {
  for (const value of [times.idleSeconds, times.maxAgeSeconds]) {
    if (!Number.isInteger(value) || value <= 0) {
      throw new RangeError("session times must be positive integer seconds");
    }
  }
}

function newSid(): string {
  return randomBytes(16).toString("base64url");
}

function newSecret(): string {
  return randomBytes(32).toString("base64url");
}

function hashSecret(secret: string): Buffer {
  return createHash("sha256").update(secret).digest();
}

function parseToken(token: string): { sid: string; secret: string } | null {
  if (typeof token !== "string") {
    return null;
  }
  const parts = token.split(".");
  if (parts.length !== 2 || !SID_PATTERN.test(parts[0]) || !SECRET_PATTERN.test(parts[1])) {
    return null;
  }
  return { sid: parts[0], secret: parts[1] };
}

function copyIdentity(identity: SessionIdentity): SessionIdentity {
  const copy: SessionIdentity = { subject: identity.subject, groups: [...identity.groups] };
  if (identity.email !== undefined) {
    copy.email = identity.email;
  }
  return copy;
}

// ---------------------------------------------------------------------------
// Memory store: tests, and a reference for the contract the Valkey store keeps.

interface MemoryRecord {
  identity: SessionIdentity;
  createdMs: number;
  expiresAtMs: number;
  rt: Buffer;
  prevRt?: Buffer;
  graceUntilMs?: number;
  usedPrefixes: string[];
}

export function createMemorySessionStore(opts: { now?: () => number; graceWindowMs?: number } = {}): SessionStore {
  const now = opts.now ?? Date.now;
  const graceWindowMs = opts.graceWindowMs ?? DEFAULT_ROTATION_GRACE_MS;
  const records = new Map<string, MemoryRecord>();

  return {
    async create(identity, times) {
      assertTimes(times);
      const sid = newSid();
      const secret = newSecret();
      const createdMs = now();
      records.set(sid, {
        identity: copyIdentity(identity),
        createdMs,
        expiresAtMs: createdMs + Math.min(times.idleSeconds, times.maxAgeSeconds) * 1000,
        rt: hashSecret(secret),
        usedPrefixes: [],
      });
      return { sid, refreshToken: `${sid}.${secret}` };
    },

    async refresh(refreshToken, times) {
      assertTimes(times);
      const parsed = parseToken(refreshToken);
      if (!parsed) {
        return { ok: false, reason: "invalid" };
      }
      const record = records.get(parsed.sid);
      if (!record) {
        return { ok: false, reason: "invalid" };
      }
      const nowMs = now();
      if (record.expiresAtMs <= nowMs) {
        records.delete(parsed.sid);
        return { ok: false, reason: "invalid" };
      }
      const remainingMs = record.createdMs + times.maxAgeSeconds * 1000 - nowMs;
      if (remainingMs <= 0) {
        records.delete(parsed.sid);
        return { ok: false, reason: "invalid" };
      }

      const presented = hashSecret(parsed.secret);
      if (timingSafeEqual(record.rt, presented)) {
        const nextSecret = newSecret();
        const usedPrefix = record.rt.toString("hex").slice(0, USED_PREFIX_LEN);
        record.prevRt = record.rt;
        record.rt = hashSecret(nextSecret);
        record.graceUntilMs = nowMs + graceWindowMs;
        record.usedPrefixes.push(usedPrefix);
        if (record.usedPrefixes.length > MAX_USED_TOKEN_HISTORY) {
          record.usedPrefixes.splice(0, record.usedPrefixes.length - MAX_USED_TOKEN_HISTORY);
        }
        record.expiresAtMs = nowMs + Math.min(times.idleSeconds * 1000, remainingMs);
        return {
          ok: true,
          sid: parsed.sid,
          identity: copyIdentity(record.identity),
          refreshToken: `${parsed.sid}.${nextSecret}`,
        };
      }

      if (record.prevRt && timingSafeEqual(record.prevRt, presented)) {
        if (record.graceUntilMs !== undefined && nowMs <= record.graceUntilMs) {
          record.expiresAtMs = nowMs + Math.min(times.idleSeconds * 1000, remainingMs);
          return { ok: true, sid: parsed.sid, identity: copyIdentity(record.identity) };
        }
        records.delete(parsed.sid);
        return { ok: false, reason: "reused", sid: parsed.sid };
      }

      const presentedPrefix = presented.toString("hex").slice(0, USED_PREFIX_LEN);
      if (record.usedPrefixes.includes(presentedPrefix)) {
        records.delete(parsed.sid);
        return { ok: false, reason: "reused", sid: parsed.sid };
      }

      return { ok: false, reason: "invalid" };
    },

    async revoke(sid) {
      records.delete(sid);
    },

    async exists(sid) {
      const record = records.get(sid);
      return record !== undefined && record.expiresAtMs > now();
    },
  };
}

// ---------------------------------------------------------------------------
// Valkey store.
//
// Record: hash hibernator:ui:sess:<sid> with sub, email, groups (JSON), created
// (whole seconds, Valkey clock), rt (hex SHA-256 of the current secret), prev_rt
// and grace_until (for multi-tab concurrency), and used (bounded comma-separated
// 32-hex prefixes of previously rotated secrets for reuse detection). The key TTL
// is min(idle, created + maxAge - now), recomputed on every refresh, so nothing
// needs a cleanup job. Both scripts read TIME inside Valkey, so replicas with
// skewed clocks agree on when a session ends. created is truncated to the second,
// which can only make the cap earlier, never later.

const CREATE_SCRIPT = `
local t = redis.call('TIME')
local nowSec = tonumber(t[1])
local nowMs = nowSec * 1000 + math.floor(tonumber(t[2]) / 1000)
redis.call('DEL', KEYS[1])
redis.call('HSET', KEYS[1], 'sub', ARGV[1], 'groups', ARGV[2], 'created', nowSec, 'rt', ARGV[3])
if ARGV[4] ~= '' then
  redis.call('HSET', KEYS[1], 'email', ARGV[4])
end
-- Same arithmetic as the rotate script: measure the cap from the truncated created,
-- so the key never outlives created + maxAge.
local remainingMs = nowSec * 1000 + tonumber(ARGV[6]) * 1000 - nowMs
redis.call('PEXPIRE', KEYS[1], math.min(tonumber(ARGV[5]) * 1000, remainingMs))
return 1
`;

// Atomically verifies the presented refresh secret hash, rotates to the new hash,
// honours the previous hash inside the multi-tab grace window, and revokes the
// entire session if any already-rotated hash is replayed outside grace. A never-
// issued secret leaves the session untouched so a leaked sid cannot DoS the user.
const ROTATE_SCRIPT = `
local vals = redis.call('HMGET', KEYS[1], 'sub', 'email', 'groups', 'rt', 'prev_rt', 'grace_until', 'created', 'used')
local sub, email, groups, rt, prevRt, graceUntil, created, used =
  vals[1], vals[2], vals[3], vals[4], vals[5], vals[6], vals[7], vals[8]
if not sub or not groups or not rt or not created then
  return {'invalid'}
end
local createdSec = tonumber(created)
if not createdSec then
  return {'invalid'}
end
local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local remainingMs = createdSec * 1000 + tonumber(ARGV[4]) * 1000 - nowMs
if remainingMs <= 0 then
  redis.call('DEL', KEYS[1])
  return {'invalid'}
end
local ttlMs = math.min(tonumber(ARGV[3]) * 1000, remainingMs)
local presented = ARGV[1]
local presentedPrefix = string.sub(presented, 1, 32)
local maxUsed = tonumber(ARGV[6])

if presented == rt then
  local nextUsed = used and (used .. ',' .. presentedPrefix) or presentedPrefix
  local maxLen = maxUsed * 33 - 1
  if #nextUsed > maxLen then
    nextUsed = string.sub(nextUsed, #nextUsed - maxLen + 1)
  end
  redis.call(
    'HSET', KEYS[1],
    'prev_rt', rt,
    'rt', ARGV[2],
    'grace_until', tostring(nowMs + tonumber(ARGV[5])),
    'used', nextUsed
  )
  redis.call('PEXPIRE', KEYS[1], ttlMs)
  return {'rotated', sub, email or '', groups}
end

if prevRt and presented == prevRt then
  local graceEnd = tonumber(graceUntil) or 0
  if nowMs <= graceEnd then
    redis.call('PEXPIRE', KEYS[1], ttlMs)
    return {'grace', sub, email or '', groups}
  end
  redis.call('DEL', KEYS[1])
  return {'reused'}
end

if used and string.find(',' .. used .. ',', ',' .. presentedPrefix .. ',', 1, true) then
  redis.call('DEL', KEYS[1])
  return {'reused'}
end

return {'invalid'}
`;

export { parseValkeyAddr, type ValkeyAddress };

export function createValkeySessionStore(opts: {
  addr: string;
  keyPrefix?: string;
  graceWindowMs?: number;
}): SessionStore & { close(): Promise<void> } {
  const prefix = opts.keyPrefix ?? DEFAULT_KEY_PREFIX;
  const graceWindowMs = opts.graceWindowMs ?? DEFAULT_ROTATION_GRACE_MS;
  const keyFor = (sid: string) => `${prefix}sess:${sid}`;

  // Connects on first use, so building the store never opens a socket. A command
  // fails after one failed reconnect rather than queueing forever, while the
  // connection itself keeps retrying so the store recovers when Valkey returns.
  const address = parseValkeyAddr(opts.addr);
  const client = new Redis({
    host: address.host,
    port: address.port,
    username: address.username,
    password: address.password,
    db: address.db,
    tls: address.tls ? { servername: net.isIP(address.host) ? undefined : address.host } : undefined,
    lazyConnect: true,
    maxRetriesPerRequest: 1,
    connectTimeout: 2000,
    commandTimeout: 2000,
    retryStrategy: (attempt) => Math.min(attempt * 200, 2000),
  });
  // Without a listener ioredis prints connection errors, which quote the address.
  client.on("error", () => {});

  async function guard<T>(operation: () => Promise<T>): Promise<T> {
    try {
      return await operation();
    } catch {
      throw new SessionStoreUnavailableError();
    }
  }

  return {
    async create(identity, times) {
      assertTimes(times);
      const sid = newSid();
      const secret = newSecret();
      await guard(() =>
        client.eval(
          CREATE_SCRIPT,
          1,
          keyFor(sid),
          identity.subject,
          JSON.stringify(identity.groups),
          hashSecret(secret).toString("hex"),
          identity.email ?? "",
          String(times.idleSeconds),
          String(times.maxAgeSeconds),
        ),
      );
      return { sid, refreshToken: `${sid}.${secret}` };
    },

    async refresh(refreshToken, times) {
      assertTimes(times);
      const parsed = parseToken(refreshToken);
      if (!parsed) {
        return { ok: false, reason: "invalid" };
      }
      const key = keyFor(parsed.sid);
      const presentedHash = hashSecret(parsed.secret).toString("hex");
      const nextSecret = newSecret();
      const nextHash = hashSecret(nextSecret).toString("hex");
      const raw = await guard(() =>
        client.eval(
          ROTATE_SCRIPT,
          1,
          key,
          presentedHash,
          nextHash,
          String(times.idleSeconds),
          String(times.maxAgeSeconds),
          String(graceWindowMs),
          String(MAX_USED_TOKEN_HISTORY),
        ),
      );
      if (!Array.isArray(raw) || raw.length === 0) {
        return { ok: false, reason: "invalid" };
      }
      const status = raw[0];
      if (status === "reused") {
        return { ok: false, reason: "reused", sid: parsed.sid };
      }
      if (status !== "rotated" && status !== "grace") {
        return { ok: false, reason: "invalid" };
      }
      const [, sub, email, groups] = raw;
      if (typeof sub !== "string" || typeof groups !== "string") {
        return { ok: false, reason: "invalid" };
      }
      let parsedGroups: unknown;
      try {
        parsedGroups = JSON.parse(groups);
      } catch {
        return { ok: false, reason: "invalid" };
      }
      if (!Array.isArray(parsedGroups) || !parsedGroups.every((g) => typeof g === "string")) {
        return { ok: false, reason: "invalid" };
      }
      const identity: SessionIdentity = { subject: sub, groups: parsedGroups as string[] };
      if (typeof email === "string" && email !== "") {
        identity.email = email;
      }
      if (status === "rotated") {
        return { ok: true, sid: parsed.sid, identity, refreshToken: `${parsed.sid}.${nextSecret}` };
      }
      return { ok: true, sid: parsed.sid, identity };
    },

    async revoke(sid) {
      if (!SID_PATTERN.test(sid)) {
        return;
      }
      await guard(() => client.del(keyFor(sid)));
    },

    async exists(sid) {
      if (!SID_PATTERN.test(sid)) {
        return false;
      }
      // EXISTS does not touch the TTL. The TTL is min(idle, cap) and expires the key on its own.
      return (await guard(() => client.exists(keyFor(sid)))) === 1;
    },

    async close() {
      client.disconnect();
    },
  };
}

// ---------------------------------------------------------------------------
// Process-wide resolution. Next bundles route handlers and server components
// separately, so the cache lives on globalThis to keep one connection per address.

const STORES_KEY = Symbol.for("hibernator.ui.sessionStores");

function storeCache(): Map<string, SessionStore> {
  const holder = globalThis as unknown as Record<symbol, Map<string, SessionStore> | undefined>;
  let cache = holder[STORES_KEY];
  if (!cache) {
    cache = new Map();
    holder[STORES_KEY] = cache;
  }
  return cache;
}

// Takes the one field it needs rather than SessionConfig, so it does not depend on
// session.ts. Returns null in fixed mode (no Valkey address configured).
export function resolveSessionStore(config: { valkeyAddr?: string }): SessionStore | null {
  const addr = config.valkeyAddr?.trim();
  if (!addr) {
    return null;
  }
  const cache = storeCache();
  let store = cache.get(addr);
  if (!store) {
    store = createValkeySessionStore({ addr });
    cache.set(addr, store);
  }
  return store;
}
