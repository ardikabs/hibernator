import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { SessionStoreUnavailableError } from "@/lib/auth/session-store";
import type { SessionIdentity, SessionStore, SessionTimes } from "@/lib/auth/session-store";

// A harness hands the contract a store plus a way to let time pass: the memory
// store moves its fake clock, the Valkey store has no clock to move and sleeps.
export interface StoreHarness {
  store: SessionStore;
  advance(seconds: number): Promise<void>;
  graceWindowSeconds: number;
  close?(): Promise<void>;
}

const IDENTITY: SessionIdentity = {
  subject: "github:alice",
  email: "alice@example.com",
  groups: ["org:platform", "org:sre"],
};

const LONG: SessionTimes = { idleSeconds: 86400, maxAgeSeconds: 604800 };

// Short enough that the Valkey run, which sleeps for real, stays quick.
const SHORT_IDLE: SessionTimes = { idleSeconds: 2, maxAgeSeconds: 100 };
const SHORT_CAP: SessionTimes = { idleSeconds: 100, maxAgeSeconds: 4 };

export function describeSessionStoreContract(
  name: string,
  makeHarness: () => StoreHarness | Promise<StoreHarness>,
  options: { skip?: boolean; timeout?: number } = {},
): void {
  const run = describe.skipIf(Boolean(options.skip));
  run(`${name} session store contract`, { timeout: options.timeout ?? 5000 }, () => {
    let harness: StoreHarness;
    let store: SessionStore;

    beforeEach(async () => {
      harness = await makeHarness();
      store = harness.store;
    });

    afterEach(async () => {
      await harness.close?.();
    });

    it("issues a <sid>.<secret> token and rotates to a new secret on refresh", async () => {
      const { sid, refreshToken } = await store.create(IDENTITY, LONG);
      expect(sid).toMatch(/^[A-Za-z0-9_-]{22}$/);
      expect(refreshToken).toMatch(new RegExp(`^${sid}\\.[A-Za-z0-9_-]{43}$`));

      const result = await store.refresh(refreshToken, LONG);
      expect(result.ok).toBe(true);
      if (result.ok) {
        expect(result.sid).toBe(sid);
        expect(result.identity).toEqual(IDENTITY);
        expect(result.refreshToken).toMatch(new RegExp(`^${sid}\\.[A-Za-z0-9_-]{43}$`));
        expect(result.refreshToken).not.toBe(refreshToken);
      }
    });

    it("issues a different sid and secret for every session", async () => {
      const a = await store.create(IDENTITY, LONG);
      const b = await store.create(IDENTITY, LONG);
      expect(a.sid).not.toBe(b.sid);
      expect(a.refreshToken).not.toBe(b.refreshToken);
    });

    it("round-trips groups and email, and a missing email stays missing", async () => {
      const withEmail = await store.create({ subject: "gitlab:bob", email: "b@example.com", groups: ["a", "b/c", "with,comma"] }, LONG);
      const noEmail = await store.create({ subject: "gitlab:carol", groups: [] }, LONG);

      const first = await store.refresh(withEmail.refreshToken, LONG);
      expect(first).toMatchObject({
        ok: true,
        sid: withEmail.sid,
        identity: { subject: "gitlab:bob", email: "b@example.com", groups: ["a", "b/c", "with,comma"] },
      });

      const second = await store.refresh(noEmail.refreshToken, LONG);
      expect(second).toMatchObject({ ok: true, sid: noEmail.sid, identity: { subject: "gitlab:carol", groups: [] } });
      if (second.ok) {
        expect(second.identity.email).toBeUndefined();
      }
    });

    it("rejects a wrong secret and leaves the session usable", async () => {
      const { sid, refreshToken } = await store.create(IDENTITY, LONG);
      const forged = `${sid}.${"A".repeat(43)}`;

      expect(await store.refresh(forged, LONG)).toEqual({ ok: false, reason: "invalid" });
      expect(await store.refresh(forged, LONG)).toEqual({ ok: false, reason: "invalid" });

      const result = await store.refresh(refreshToken, LONG);
      expect(result.ok).toBe(true);
    });

    it("rejects an unknown sid", async () => {
      const result = await store.refresh(`${"B".repeat(22)}.${"C".repeat(43)}`, LONG);
      expect(result).toEqual({ ok: false, reason: "invalid" });
    });

    it.each([
      ["empty", ""],
      ["no separator", "abc"],
      ["empty secret", `${"B".repeat(22)}.`],
      ["empty sid", `.${"C".repeat(43)}`],
      ["extra separator", `${"B".repeat(22)}.${"C".repeat(43)}.x`],
      ["short sid", `abc.${"C".repeat(43)}`],
      ["short secret", `${"B".repeat(22)}.abc`],
      ["illegal characters", `${"B".repeat(21)}*.${"C".repeat(43)}`],
      ["whitespace", ` ${"B".repeat(22)}.${"C".repeat(43)} `],
      ["key injection", `${"B".repeat(21)}:.${"C".repeat(43)}`],
    ])("rejects a malformed token (%s) and leaves sessions usable", async (_label, token) => {
      const { refreshToken } = await store.create(IDENTITY, LONG);
      expect(await store.refresh(token, LONG)).toEqual({ ok: false, reason: "invalid" });
      expect((await store.refresh(refreshToken, LONG)).ok).toBe(true);
    });

    it("stops honouring the token once the session is revoked", async () => {
      const { sid, refreshToken } = await store.create(IDENTITY, LONG);
      const other = await store.create(IDENTITY, LONG);

      await store.revoke(sid);

      expect(await store.refresh(refreshToken, LONG)).toEqual({ ok: false, reason: "invalid" });
      expect((await store.refresh(other.refreshToken, LONG)).ok).toBe(true);
    });

    it("treats revoking an unknown or malformed sid as a no-op", async () => {
      const { refreshToken } = await store.create(IDENTITY, LONG);
      await expect(store.revoke("B".repeat(22))).resolves.toBeUndefined();
      await expect(store.revoke("")).resolves.toBeUndefined();
      await expect(store.revoke("*")).resolves.toBeUndefined();
      expect((await store.refresh(refreshToken, LONG)).ok).toBe(true);
    });

    it("slides the idle expiry on every refresh using the rotated token", async () => {
      const { refreshToken } = await store.create(IDENTITY, SHORT_IDLE);

      await harness.advance(1.2);
      const first = await store.refresh(refreshToken, SHORT_IDLE);
      expect(first.ok).toBe(true);
      const secondToken = first.ok ? first.refreshToken! : "";
      await harness.advance(1.2);
      // 2.4 s since sign-in, past the 2 s idle window, but only 1.2 s since the refresh.
      expect((await store.refresh(secondToken, SHORT_IDLE)).ok).toBe(true);
    });

    it("expires a session left idle for longer than the idle timeout", async () => {
      const { refreshToken } = await store.create(IDENTITY, SHORT_IDLE);

      await harness.advance(2.6);

      expect(await store.refresh(refreshToken, SHORT_IDLE)).toEqual({ ok: false, reason: "invalid" });
    });

    it("never extends a session past the absolute cap", async () => {
      const { refreshToken } = await store.create(IDENTITY, SHORT_CAP);

      await harness.advance(1);
      // Idle is 100 s, so only the cap can end this session.
      const first = await store.refresh(refreshToken, SHORT_CAP);
      expect(first.ok).toBe(true);
      const secondToken = first.ok ? first.refreshToken! : "";
      await harness.advance(4);
      // 5 s since sign-in against a 4 s cap, although the last refresh was 4 s ago.
      expect(await store.refresh(secondToken, SHORT_CAP)).toEqual({ ok: false, reason: "invalid" });
    });

    it.each([
      ["zero idle", { idleSeconds: 0, maxAgeSeconds: 10 }],
      ["negative idle", { idleSeconds: -1, maxAgeSeconds: 10 }],
      ["fractional idle", { idleSeconds: 1.5, maxAgeSeconds: 10 }],
      ["NaN idle", { idleSeconds: Number.NaN, maxAgeSeconds: 10 }],
      ["zero cap", { idleSeconds: 10, maxAgeSeconds: 0 }],
      ["negative cap", { idleSeconds: 10, maxAgeSeconds: -5 }],
      ["infinite cap", { idleSeconds: 10, maxAgeSeconds: Number.POSITIVE_INFINITY }],
      ["fractional cap", { idleSeconds: 10, maxAgeSeconds: 0.5 }],
    ])("rejects invalid times (%s) with a RangeError, not an unavailable error", async (_label, bad) => {
      const { refreshToken } = await store.create(IDENTITY, LONG);

      for (const call of [() => store.create(IDENTITY, bad), () => store.refresh(refreshToken, bad)]) {
        const error = await call().then(
          () => null,
          (e: unknown) => e,
        );
        expect(error).toBeInstanceOf(RangeError);
        expect(error).not.toBeInstanceOf(SessionStoreUnavailableError);
      }
      // A rejected call changed nothing.
      expect((await store.refresh(refreshToken, LONG)).ok).toBe(true);
    });

    it("lets two concurrent refreshes of one token both succeed within the grace window, rotating only once", async () => {
      const { sid, refreshToken } = await store.create(IDENTITY, LONG);

      const [a, b] = await Promise.all([store.refresh(refreshToken, LONG), store.refresh(refreshToken, LONG)]);

      expect(a.ok).toBe(true);
      expect(b.ok).toBe(true);
      if (a.ok && b.ok) {
        expect(a.sid).toBe(sid);
        expect(b.sid).toBe(sid);
        expect(a.identity).toEqual(IDENTITY);
        expect(b.identity).toEqual(IDENTITY);
        // Exactly one rotated to a new token; the concurrent caller hit grace and got no token to overwrite it with.
        const tokens = [a.refreshToken, b.refreshToken].filter((t): t is string => Boolean(t));
        expect(tokens).toHaveLength(1);
        expect(tokens[0]).not.toBe(refreshToken);
        // The newly rotated token works for the next refresh.
        expect((await store.refresh(tokens[0], LONG)).ok).toBe(true);
      }
    });

    it("revokes the entire session when the previous token is replayed after the grace window", async () => {
      const { sid, refreshToken: rt1 } = await store.create(IDENTITY, LONG);

      const first = await store.refresh(rt1, LONG);
      expect(first.ok).toBe(true);
      const rt2 = first.ok ? first.refreshToken! : "";

      // Inside grace: rt1 still succeeds without rotating.
      const grace = await store.refresh(rt1, LONG);
      expect(grace).toEqual({ ok: true, sid, identity: IDENTITY });

      // Past grace: replaying rt1 is reuse detection and kills the whole session, including rt2.
      await harness.advance(harness.graceWindowSeconds + 0.5);
      expect(await store.refresh(rt1, LONG)).toEqual({ ok: false, reason: "reused", sid });
      expect(await store.refresh(rt2, LONG)).toEqual({ ok: false, reason: "invalid" });
    });

    it("revokes the entire session when an older rotated token (2+ rotations ago) is replayed", async () => {
      const { sid, refreshToken: rt1 } = await store.create(IDENTITY, LONG);

      const r1 = await store.refresh(rt1, LONG);
      expect(r1.ok).toBe(true);
      const rt2 = r1.ok ? r1.refreshToken! : "";

      const r2 = await store.refresh(rt2, LONG);
      expect(r2.ok).toBe(true);
      const rt3 = r2.ok ? r2.refreshToken! : "";

      // Even immediately (without waiting for grace), rt1 is no longer prev_rt — it is an older used token.
      expect(await store.refresh(rt1, LONG)).toEqual({ ok: false, reason: "reused", sid });
      expect(await store.refresh(rt3, LONG)).toEqual({ ok: false, reason: "invalid" });
    });

    it("reports a live session as existing, and unknown or malformed sids as not", async () => {
      const { sid } = await store.create(IDENTITY, LONG);
      expect(await store.exists(sid)).toBe(true);
      expect(await store.exists("B".repeat(22))).toBe(false);
      expect(await store.exists("")).toBe(false);
      expect(await store.exists("*")).toBe(false);
    });

    it("reports a revoked session as gone and leaves others alone", async () => {
      const { sid } = await store.create(IDENTITY, LONG);
      const other = await store.create(IDENTITY, LONG);
      await store.revoke(sid);
      expect(await store.exists(sid)).toBe(false);
      expect(await store.exists(other.sid)).toBe(true);
    });

    it("reports a session idle past its timeout as gone", async () => {
      const { sid } = await store.create(IDENTITY, SHORT_IDLE);
      await harness.advance(2.6);
      expect(await store.exists(sid)).toBe(false);
    });

    it("reports a session past the absolute cap as gone", async () => {
      const { sid } = await store.create(IDENTITY, SHORT_CAP);
      await harness.advance(4.6);
      expect(await store.exists(sid)).toBe(false);
    });

    it("does not slide the expiry when asked", async () => {
      const { sid } = await store.create(IDENTITY, SHORT_IDLE);
      await harness.advance(1.2);
      expect(await store.exists(sid)).toBe(true);
      await harness.advance(1.2);
      expect(await store.exists(sid)).toBe(false);
    });

    it("reports a session that was reuse-revoked as gone", async () => {
      const { sid, refreshToken: rt1 } = await store.create(IDENTITY, LONG);
      const r1 = await store.refresh(rt1, LONG);
      const rt2 = r1.ok ? r1.refreshToken! : "";
      await store.refresh(rt2, LONG);
      await store.refresh(rt1, LONG);
      expect(await store.exists(sid)).toBe(false);
    });
  });
}
