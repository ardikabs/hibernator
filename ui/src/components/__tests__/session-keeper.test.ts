import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSessionKeeper, REFRESH_LEAD_MS } from "@/components/session-keeper";
import type { RefreshResult } from "@/lib/auth/refresh-client";

const T0 = new Date("2026-12-06T10:00:00.000Z");

function inSeconds(seconds: number): Date {
  return new Date(T0.getTime() + seconds * 1000);
}

function setup(expiresInSeconds: number, results: RefreshResult[] = []) {
  const queue = [...results];
  const refresh = vi.fn(async (): Promise<RefreshResult> => queue.shift() ?? { ok: false, reason: "unauthorized" });
  let listener: ((expiresAt: Date) => void) | null = null;
  const subscribe = vi.fn((fn: (expiresAt: Date) => void) => {
    listener = fn;
    return () => {
      listener = null;
    };
  });
  const keeper = createSessionKeeper({ expiresAt: inSeconds(expiresInSeconds), refresh, subscribe });
  return { keeper, refresh, subscribe, emit: (d: Date) => listener?.(d) };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(T0);
});

afterEach(() => {
  vi.useRealTimers();
});

describe("session keeper", () => {
  it("refreshes about 60 s before the access cookie expires", async () => {
    const { keeper, refresh } = setup(300, [{ ok: true, expiresAt: inSeconds(600) }]);
    keeper.start();

    await vi.advanceTimersByTimeAsync(300_000 - REFRESH_LEAD_MS - 1000);
    expect(refresh).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1500);
    expect(refresh).toHaveBeenCalledTimes(1);
    keeper.stop();
  });

  it("schedules the next refresh from the expiry the refresh returned", async () => {
    const { keeper, refresh } = setup(300, [
      { ok: true, expiresAt: inSeconds(600) },
      { ok: true, expiresAt: inSeconds(900) },
    ]);
    keeper.start();

    await vi.advanceTimersByTimeAsync(300_000 - REFRESH_LEAD_MS + 10);
    expect(refresh).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(300_000);
    expect(refresh).toHaveBeenCalledTimes(2);
    keeper.stop();
  });

  it("follows an expiry learnt from a refresh made elsewhere on the page", async () => {
    const { keeper, refresh, emit } = setup(120);
    keeper.start();
    emit(inSeconds(1200));

    await vi.advanceTimersByTimeAsync(600_000);
    expect(refresh).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(600_000);
    expect(refresh).toHaveBeenCalledTimes(1);
    keeper.stop();
  });

  it("refreshes when the tab becomes visible or the network returns with under 60 s left", async () => {
    const { keeper, refresh } = setup(300, [{ ok: true, expiresAt: inSeconds(600) }, { ok: true, expiresAt: inSeconds(900) }]);
    keeper.start();

    await keeper.check();
    expect(refresh).not.toHaveBeenCalled();

    vi.setSystemTime(inSeconds(250));
    await keeper.check();
    expect(refresh).toHaveBeenCalledTimes(1);

    vi.setSystemTime(inSeconds(560));
    await keeper.check();
    expect(refresh).toHaveBeenCalledTimes(2);
    keeper.stop();
  });

  it("refreshes after the cookie already expired, for a tab woken from sleep", async () => {
    const { keeper, refresh } = setup(300, [{ ok: true, expiresAt: inSeconds(3600) }]);
    keeper.start();
    vi.setSystemTime(inSeconds(900));
    await keeper.check();
    expect(refresh).toHaveBeenCalledTimes(1);
    keeper.stop();
  });

  it("stops for good when the session is gone or refresh is disabled", async () => {
    for (const reason of ["unauthorized", "disabled"] as const) {
      const { keeper, refresh } = setup(100, [{ ok: false, reason }]);
      keeper.start();
      await vi.advanceTimersByTimeAsync(100_000);
      expect(refresh).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(600_000);
      expect(refresh).toHaveBeenCalledTimes(1);
      keeper.stop();
    }
  });

  it("retries a few times when the store is unavailable, then waits for the user to come back", async () => {
    const { keeper, refresh } = setup(100, Array.from({ length: 20 }, () => ({ ok: false, reason: "unavailable" }) as const));
    keeper.start();

    await vi.advanceTimersByTimeAsync(3_600_000);
    const attempts = refresh.mock.calls.length;
    expect(attempts).toBeGreaterThan(1);
    expect(attempts).toBeLessThanOrEqual(6);

    await keeper.check();
    expect(refresh.mock.calls.length).toBe(attempts + 1);
    keeper.stop();
  });

  it("does nothing after stop", async () => {
    const { keeper, refresh, emit } = setup(100);
    keeper.start();
    keeper.stop();
    emit(inSeconds(200));
    await vi.advanceTimersByTimeAsync(600_000);
    await keeper.check();
    expect(refresh).not.toHaveBeenCalled();
  });
});
