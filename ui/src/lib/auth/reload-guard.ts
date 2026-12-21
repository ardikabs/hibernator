import { getClientBasePath, withBasePath } from "@/lib/base-path";

export const RELOAD_GUARD_KEY = "hibernator:auth-proxy-reload";
export const RELOAD_GUARD_MAX = 2;
export const RELOAD_GUARD_WINDOW_MS = 5 * 60_000;

export interface ReloadGuardOptions {
  reload?: () => void;
  storage?: Pick<Storage, "getItem" | "setItem"> | null;
  now?: () => number;
}

function defaultStorage(): Pick<Storage, "getItem" | "setItem"> | null {
  try {
    return typeof window === "undefined" ? null : window.sessionStorage;
  } catch {
    return null;
  }
}

// guardedReload reloads the page so the auth proxy can send the browser through sign-in, at most
// RELOAD_GUARD_MAX times per rolling RELOAD_GUARD_WINDOW_MS (tracked in sessionStorage), so a proxy
// that keeps answering 401 cannot cause a reload loop. Without usable storage it never reloads.
// One expiry makes several parallel calls answer 401; the first one reloads the page, so the rest of this
// page lifetime must not spend more of the sessionStorage budget or reload again.
let reloadScheduledThisPage = false;

export function guardedReload(options: ReloadGuardOptions = {}): boolean {
  if (reloadScheduledThisPage) {
    return true;
  }
  const reload = options.reload ?? (typeof window === "undefined" ? undefined : () => window.location.reload());
  if (!reload) {
    return false;
  }
  const storage = options.storage === undefined ? defaultStorage() : options.storage;
  if (!storage) {
    return false;
  }
  const current = (options.now ?? Date.now)();
  try {
    let stamps: number[] = [];
    try {
      const parsed: unknown = JSON.parse(storage.getItem(RELOAD_GUARD_KEY) ?? "[]");
      if (Array.isArray(parsed)) {
        stamps = parsed.filter((t): t is number => typeof t === "number" && current - t < RELOAD_GUARD_WINDOW_MS);
      }
    } catch {
      stamps = [];
    }
    if (stamps.length >= RELOAD_GUARD_MAX) {
      return false;
    }
    storage.setItem(RELOAD_GUARD_KEY, JSON.stringify([...stamps, current]));
  } catch {
    return false;
  }
  reloadScheduledThisPage = true;
  reload();
  return true;
}

// Test-only: clears the per-page flag so each test starts as a fresh page load.
export function resetReloadGuardForTests(): void {
  reloadScheduledThisPage = false;
}

export type SessionProbeResult = "ok" | "unauthorized" | "unavailable";

export interface SessionProbeOptions extends ReloadGuardOptions {
  fetchImpl?: typeof fetch;
  base?: string;
}

// probeSession asks the BFF whether the proxy session is still valid. EventSource cannot send
// Accept: application/json, so a dead session only shows up as a closed stream; this probe sends it
// and, on 401, triggers the same guarded reload as the API client.
export async function probeSession(options: SessionProbeOptions = {}): Promise<SessionProbeResult> {
  const fetchImpl = options.fetchImpl ?? ((...args: Parameters<typeof fetch>) => fetch(...args));
  let response: Response;
  try {
    response = await fetchImpl(withBasePath("/api/auth/me", options.base ?? getClientBasePath()), {
      headers: { Accept: "application/json" },
      credentials: "same-origin",
    });
  } catch {
    return "unavailable";
  }
  if (response.status === 401) {
    guardedReload(options);
    return "unauthorized";
  }
  return response.ok ? "ok" : "unavailable";
}
