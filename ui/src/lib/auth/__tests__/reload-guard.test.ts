import { beforeEach, describe, expect, it, vi } from "vitest";
import { guardedReload, RELOAD_GUARD_KEY, resetReloadGuardForTests } from "@/lib/auth/reload-guard";

function memoryStorage() {
  const store = new Map<string, string>();
  return {
    getItem: vi.fn((k: string) => store.get(k) ?? null),
    setItem: vi.fn((k: string, v: string) => void store.set(k, v)),
  };
}

beforeEach(() => {
  resetReloadGuardForTests();
});

describe("guardedReload", () => {
  it("reloads once and writes one stamp when a 401 burst makes several parallel calls", () => {
    const storage = memoryStorage();
    const reload = vi.fn();
    const results = Array.from({ length: 5 }, () => guardedReload({ reload, storage, now: () => 1000 }));

    expect(results).toEqual([true, true, true, true, true]);
    expect(reload).toHaveBeenCalledTimes(1);
    expect(storage.setItem).toHaveBeenCalledTimes(1);
    expect(JSON.parse(storage.setItem.mock.calls[0][1])).toEqual([1000]);
  });

  it("keeps the sessionStorage budget for the next page load after a reload", () => {
    const storage = memoryStorage();
    const reload = vi.fn();
    guardedReload({ reload, storage, now: () => 1000 });
    guardedReload({ reload, storage, now: () => 1000 });
    expect(reload).toHaveBeenCalledTimes(1);

    // Simulate the page reload: the module starts fresh, the stamp survives in sessionStorage.
    resetReloadGuardForTests();
    expect(guardedReload({ reload, storage, now: () => 2000 })).toBe(true);
    expect(reload).toHaveBeenCalledTimes(2);

    // Two stamps are now inside the window, so the next page load gets no automatic reload.
    resetReloadGuardForTests();
    expect(guardedReload({ reload, storage, now: () => 3000 })).toBe(false);
    expect(reload).toHaveBeenCalledTimes(2);

    // Once the stamps age out of the rolling 5 minutes, reloads are allowed again.
    resetReloadGuardForTests();
    expect(guardedReload({ reload, storage, now: () => 1000 + 5 * 60_000 })).toBe(true);
    expect(reload).toHaveBeenCalledTimes(3);
    // The 2000 stamp is still inside the window at this point, the 1000 stamp has aged out.
    expect(JSON.parse(storage.getItem(RELOAD_GUARD_KEY) ?? "[]")).toEqual([2000, 1000 + 5 * 60_000]);
  });

  it("does not reload when sessionStorage is unavailable", () => {
    const reload = vi.fn();
    expect(guardedReload({ reload, storage: null })).toBe(false);
    expect(reload).not.toHaveBeenCalled();

    // The page-level flag is not set by a call that never reloaded, so a later call with storage can still reload.
    const storage = memoryStorage();
    expect(guardedReload({ reload, storage, now: () => 1000 })).toBe(true);
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("does not reload when storage throws on write", () => {
    const reload = vi.fn();
    const storage = { getItem: () => null, setItem: () => { throw new Error("quota"); } };
    expect(guardedReload({ reload, storage, now: () => 1000 })).toBe(false);
    expect(reload).not.toHaveBeenCalled();
  });
});
