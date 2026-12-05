import { describe, expect, it } from "vitest";
import { createApiTokenReader, resolveApiTokenFile } from "@/lib/proxy/api-token";

function jwtExpiringAt(expSeconds: number, tag = "a"): string {
  const b64 = (v: object) => Buffer.from(JSON.stringify(v)).toString("base64url");
  return `${b64({ alg: "RS256" })}.${b64({ exp: expSeconds, tag })}.sig`;
}

function harness(initial: string) {
  const state = { content: initial, reads: 0, nowMs: Date.UTC(2026, 11, 2, 12, 0, 0), fail: false };
  const reader = createApiTokenReader({
    path: "/var/run/secrets/hibernator/api/token",
    readFile: async () => {
      state.reads += 1;
      if (state.fail) {
        throw new Error("ENOENT");
      }
      return state.content;
    },
    now: () => state.nowMs,
  });
  return { state, reader };
}

describe("resolveApiTokenFile", () => {
  it("defaults to the chart's projected token path and honours BFF_API_TOKEN_FILE", () => {
    expect(resolveApiTokenFile({})).toBe("/var/run/secrets/hibernator/api/token");
    expect(resolveApiTokenFile({ BFF_API_TOKEN_FILE: " /tmp/t " })).toBe("/tmp/t");
  });
});

describe("createApiTokenReader", () => {
  it("returns the trimmed token and reuses it while it is fresh", async () => {
    const exp = Date.UTC(2026, 11, 2, 12, 10, 0) / 1000;
    const token = jwtExpiringAt(exp);
    const { state, reader } = harness(`${token}\n`);

    expect(await reader.get()).toBe(token);
    state.nowMs += 5_000;
    expect(await reader.get()).toBe(token);
    expect(state.reads).toBe(1);
  });

  it("re-reads after the refresh interval so kubelet rotation is picked up", async () => {
    const exp = Date.UTC(2026, 11, 2, 13, 0, 0) / 1000;
    const { state, reader } = harness(jwtExpiringAt(exp, "old"));
    await reader.get();

    const rotated = jwtExpiringAt(exp + 3600, "new");
    state.content = rotated;
    state.nowMs += 61_000;
    expect(await reader.get()).toBe(rotated);
    expect(state.reads).toBe(2);
  });

  it("re-reads sooner when the token is about to expire", async () => {
    const exp = Date.UTC(2026, 11, 2, 12, 0, 40) / 1000; // 40s of life left
    const { state, reader } = harness(jwtExpiringAt(exp, "old"));
    await reader.get();

    state.content = jwtExpiringAt(exp + 600, "new");
    state.nowMs += 15_000; // 25s left, inside the 30s safety margin
    expect(await reader.get()).toBe(state.content);
    expect(state.reads).toBe(2);
  });

  it("re-reads on every call when the token has no readable expiry", async () => {
    const { state, reader } = harness("opaque-token");
    await reader.get();
    await reader.get();
    expect(state.reads).toBe(2);
  });

  it("fails when the file is missing or empty, and never serves a stale token past its expiry", async () => {
    const exp = Date.UTC(2026, 11, 2, 12, 5, 0) / 1000;
    const { state, reader } = harness(jwtExpiringAt(exp));
    await reader.get();

    state.fail = true;
    state.nowMs += 70_000; // refresh due, but the file is gone
    // Within its lifetime the last good token is still usable.
    expect(await reader.get()).toBeTruthy();

    state.nowMs += 10 * 60_000; // now past exp
    await expect(reader.get()).rejects.toThrow(/BFF_API_TOKEN_FILE|token file/i);

    state.fail = false;
    state.content = "   \n";
    await expect(reader.get()).rejects.toThrow(/empty/i);
  });

  it("does not leak the token in its error messages", async () => {
    const { state, reader } = harness(jwtExpiringAt(1));
    state.fail = true;
    const err = await reader.get().catch((e: Error) => e);
    expect((err as Error).message).not.toContain("eyJ");
  });
});
