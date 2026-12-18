import { SESSION_HINT_COOKIE_NAME, sanitizeReturnTo } from "@/lib/auth/cookies";
import { getClientAuthMode, type AuthMode } from "@/lib/auth/client-mode";
import { probeSession, type SessionProbeOptions } from "@/lib/auth/reload-guard";
import { getClientBasePath, withBasePath } from "@/lib/base-path";

// Browser side of the session refresh (see the session design). Everything here talks to the
// BFF over HTTP only: POST /api/auth/refresh renews the access cookie from the refresh cookie,
// which page scripts can never read.

export type RefreshResult =
  | { ok: true; expiresAt: Date }
  | { ok: false; reason: "disabled" | "unauthorized" | "unavailable" };

export const REFRESH_PATH = "/api/auth/refresh";

// The request header proxy.ts sets so a server component can learn the current path and query.
export const PATH_HEADER = "x-hibernator-path";

// The page layout redirects here when the access cookie is gone but a refresh is worth trying.
// `base` is the gateway sub-path: both the bounce route and the page it returns to are browser URLs.
export function refreshBounceHref(path: string | null | undefined, base: string = ""): string {
  const returnTo = withBasePath(sanitizeReturnTo(path), base);
  return `${withBasePath(REFRESH_PATH, base)}?returnTo=${encodeURIComponent(returnTo)}`;
}

let inflight: Promise<RefreshResult> | null = null;
let disabled = false;
const listeners = new Set<(expiresAt: Date) => void>();

// resetRefreshClientForTests forgets the per-page state a test leaves behind.
export function resetRefreshClientForTests(): void {
  inflight = null;
  disabled = false;
  listeners.clear();
}

// onRefreshed reports every successful refresh on this page, whoever asked for it.
export function onRefreshed(listener: (expiresAt: Date) => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

// The hint cookie exists only in refresh mode and is cleared whenever a refresh fails or the user
// signs out, so without it there is nothing to refresh and no request is worth making. Outside a
// browser (tests, SSR) there is no cookie jar to consult, so the answer is "maybe".
function hintPresent(): boolean {
  if (typeof document === "undefined") {
    return true;
  }
  return document.cookie.split(";").some((part) => part.trim().startsWith(`${SESSION_HINT_COOKIE_NAME}=`));
}

// refreshPossible is false when a refresh cannot help: the server said refresh is off, or the page
// holds no session hint. Callers use it to leave fixed mode exactly as it was.
// In auth-proxy mode there is no refresh endpoint: the proxy owns the session.
export function refreshPossible(): boolean {
  return getClientAuthMode() !== "auth-proxy" && !disabled && hintPresent();
}

async function requestRefresh(fetchImpl: typeof fetch): Promise<RefreshResult> {
  let response: Response;
  try {
    response = await fetchImpl(withBasePath(REFRESH_PATH, getClientBasePath()), {
      method: "POST",
      credentials: "same-origin",
      headers: { "X-Requested-With": "hibernator" },
    });
  } catch {
    return { ok: false, reason: "unavailable" };
  }

  if (response.status === 404) {
    disabled = true;
    return { ok: false, reason: "disabled" };
  }
  if (response.status === 401) {
    return { ok: false, reason: "unauthorized" };
  }
  if (response.status !== 200) {
    return { ok: false, reason: "unavailable" };
  }

  try {
    const body = (await response.json()) as { expiresAt?: unknown };
    const expiresAt = typeof body.expiresAt === "string" ? new Date(body.expiresAt) : null;
    if (!expiresAt || Number.isNaN(expiresAt.getTime())) {
      return { ok: false, reason: "unavailable" };
    }
    for (const listener of [...listeners]) {
      listener(expiresAt);
    }
    return { ok: true, expiresAt };
  } catch {
    return { ok: false, reason: "unavailable" };
  }
}

// refreshSession renews the access cookie. Concurrent callers on a page share one request, and a
// "refresh is off" answer is remembered for the life of the page.
export function refreshSession(fetchImpl: typeof fetch = (...args) => fetch(...args)): Promise<RefreshResult> {
  if (!refreshPossible()) {
    return Promise.resolve({ ok: false, reason: "disabled" });
  }
  if (!inflight) {
    inflight = requestRefresh(fetchImpl).finally(() => {
      inflight = null;
    });
  }
  return inflight;
}

export interface StreamRecovery {
  // closed is for a stream the browser gave up on (it never retries a 401). It tries one refresh
  // and one reconnect, and gives up if that was already tried since the stream last opened.
  closed(): Promise<void>;
  // opened re-arms the single attempt: a stream that connected again earned another one later.
  opened(): void;
  dispose(): void;
}

export function createStreamRecovery(options: {
  reconnect: () => void;
  giveUp: () => void;
  refresh?: () => Promise<RefreshResult>;
  // auth-proxy mode: probe the session instead of refreshing (default: the client's current mode).
  mode?: AuthMode;
  probe?: (options?: SessionProbeOptions) => Promise<"ok" | "unauthorized" | "unavailable">;
}): StreamRecovery {
  const probe = options.probe ?? probeSession;
  const refresh = options.refresh ?? (() => refreshSession());
  let attempted = false;
  let disposed = false;

  return {
    async closed() {
      if (disposed) {
        return;
      }
      if (attempted) {
        options.giveUp();
        return;
      }
      attempted = true;
      if ((options.mode ?? getClientAuthMode()) === "auth-proxy") {
        // A 401 here triggers the guarded reload inside probeSession; a healthy session means the
        // stream died for another reason, so reconnect once.
        const outcome = await probe();
        if (disposed) {
          return;
        }
        if (outcome === "ok") {
          options.reconnect();
        } else {
          options.giveUp();
        }
        return;
      }
      const result = await refresh();
      if (disposed) {
        return;
      }
      if (result.ok) {
        options.reconnect();
      } else {
        options.giveUp();
      }
    },
    opened() {
      attempted = false;
    },
    dispose() {
      disposed = true;
    },
  };
}
