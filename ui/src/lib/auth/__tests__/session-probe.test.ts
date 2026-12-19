import { beforeEach, describe, expect, it, vi } from "vitest";
import { createStreamRecovery, refreshPossible, refreshSession } from "@/lib/auth/refresh-client";
import { setClientAuthMode } from "@/lib/auth/client-mode";
import { probeSession, resetReloadGuardForTests } from "@/lib/auth/reload-guard";

function memoryStorage() {
  const store = new Map<string, string>();
  return { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) };
}
const res = (status: number) => new Response("{}", { status });

beforeEach(() => {
  resetReloadGuardForTests();
});

describe("probeSession", () => {
  it("probes the prefixed me endpoint with Accept json and reloads on 401", async () => {
    const fetchImpl = vi.fn(async () => res(401));
    const reload = vi.fn();
    const result = await probeSession({ fetchImpl: fetchImpl as never, reload, storage: memoryStorage(), base: "/hibernator" });
    expect(result).toBe("unauthorized");
    expect(fetchImpl).toHaveBeenCalledWith("/hibernator/api/auth/me", {
      headers: { Accept: "application/json" },
      credentials: "same-origin",
    });
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("does not reload for a healthy session or an unreachable server", async () => {
    const reload = vi.fn();
    expect(await probeSession({ fetchImpl: (async () => res(200)) as never, reload, storage: memoryStorage() })).toBe("ok");
    expect(await probeSession({ fetchImpl: (async () => { throw new Error("x"); }) as never, reload, storage: memoryStorage() })).toBe("unavailable");
    expect(reload).not.toHaveBeenCalled();
  });

  it("is bounded by the shared reload guard", async () => {
    const reload = vi.fn();
    const storage = memoryStorage();
    for (let i = 0; i < 4; i += 1) {
      // Each probe 401 is a separate page load, so the per-page flag is reset between iterations.
      resetReloadGuardForTests();
      await probeSession({ fetchImpl: (async () => res(401)) as never, reload, storage, now: () => 1000 + i });
    }
    expect(reload).toHaveBeenCalledTimes(2);
  });
});

describe("auth-proxy stream recovery", () => {
  it("probes instead of refreshing, reconnects on a healthy session, and gives up on 401", async () => {
    const refresh = vi.fn();
    const reconnect = vi.fn();
    const giveUp = vi.fn();
    const probe = vi.fn(async () => "ok" as const);
    const rec = createStreamRecovery({ mode: "auth-proxy", reconnect, giveUp, refresh, probe });
    await rec.closed();
    expect(probe).toHaveBeenCalledTimes(1);
    expect(reconnect).toHaveBeenCalledTimes(1);
    expect(refresh).not.toHaveBeenCalled();

    const probe401 = vi.fn(async () => "unauthorized" as const);
    const rec2 = createStreamRecovery({ mode: "auth-proxy", reconnect, giveUp, refresh, probe: probe401 });
    await rec2.closed();
    expect(giveUp).toHaveBeenCalledTimes(1);
    expect(refresh).not.toHaveBeenCalled();
  });

  it("keeps the legacy refresh path in session mode", async () => {
    const refresh = vi.fn(async () => ({ ok: true as const, expiresAt: new Date() }));
    const probe = vi.fn();
    const reconnect = vi.fn();
    await createStreamRecovery({ mode: "session", reconnect, giveUp: vi.fn(), refresh, probe }).closed();
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(probe).not.toHaveBeenCalled();
    expect(reconnect).toHaveBeenCalledTimes(1);
  });
});

describe("refresh in auth-proxy mode", () => {
  it("is never possible and never issues a request", async () => {
    setClientAuthMode("auth-proxy");
    try {
      const fetchImpl = vi.fn();
      expect(refreshPossible()).toBe(false);
      expect(await refreshSession(fetchImpl as never)).toEqual({ ok: false, reason: "disabled" });
      expect(fetchImpl).not.toHaveBeenCalled();
    } finally {
      setClientAuthMode("session");
    }
  });
});
