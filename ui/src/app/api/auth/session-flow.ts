import { NextResponse } from "next/server";
import {
  buildClearedCookieOptions,
  buildHintCookieOptions,
  buildRefreshCookieOptions,
  buildTokenCookieOptions,
  REFRESH_COOKIE_NAME,
  REFRESH_COOKIE_PATH,
  SESSION_HINT_COOKIE_NAME,
  TOKEN_COOKIE_NAME,
} from "@/lib/auth/cookies";
import {
  issueSession,
  readSession,
  refreshEnabled,
  type SessionConfig,
  type SessionIdentity,
} from "@/lib/auth/session";
import {
  parseRefreshTokenSid,
  resolveSessionStore,
  SessionStoreUnavailableError,
} from "@/lib/auth/session-store";

// Shared by the routes that start or renew a session. Not a route itself: Next serves only route.ts.
// Nothing here logs a token, a hash or a cookie value; a log line carries a sid at most.

export interface IssuedSession {
  token: string;
  ttlSeconds: number;
  // Present on sign-in and on a rotating refresh; omitted in fixed mode, fallback, and grace hits.
  refreshToken?: string;
  // True when a concurrent refresh hit the grace window: slide the hint cookie, do not overwrite hibernator_refresh.
  grace?: boolean;
  // True when Valkey was unreachable in best-effort mode and sign-in fell back to a fixed cookie.
  fallback?: boolean;
}

export function sessionStoreUnavailableResponse(): NextResponse {
  return NextResponse.json(
    { code: "session_store_unavailable", message: "The session store is unavailable" },
    { status: 503 },
  );
}

export function refreshDisabledResponse(): NextResponse {
  return NextResponse.json({ code: "refresh_disabled", message: "Session refresh is not enabled" }, { status: 404 });
}

// Signs the access cookie for a fresh sign-in. In refresh mode it first creates the server-side
// session and the access cookie carries its sid; with no Valkey address it is today's one cookie.
// When the store is unreachable: fails with SessionStoreUnavailableError if
// BFF_ENFORCE_SERVER_SESSION=true, or falls back to a fixed-mode cookie (no sid, no refresh cookie)
// in best-effort mode (default).
export async function createSession(identity: SessionIdentity, config: SessionConfig): Promise<IssuedSession> {
  const store = resolveSessionStore(config);
  if (!store) {
    return issueSession(identity, config);
  }
  try {
    const { sid, refreshToken } = await store.create(identity, {
      idleSeconds: config.idleTimeoutSeconds,
      maxAgeSeconds: config.maxAgeSeconds,
    });
    const { token, ttlSeconds } = await issueSession(identity, config, sid);
    console.info(`hibernator-ui: session created sid=${sid}`);
    return { token, ttlSeconds, refreshToken };
  } catch (err) {
    if (!(err instanceof SessionStoreUnavailableError) || config.enforceServerSession) {
      throw err;
    }
    console.warn("hibernator-ui: session store unavailable during sign-in; falling back to fixed session");
    const fixed = await issueSession(identity, { ...config, ttlSeconds: config.fallbackTtlSeconds });
    return { ...fixed, fallback: true };
  }
}

// Sets the access cookie, and in refresh mode the rotated refresh cookie and hint cookie. In refresh
// mode the access cookie's Max-Age matches the idle timeout while the JWT's exp claim strictly
// enforces the short access TTL (issued.ttlSeconds, default 300 s); keeping the expired JWT in the
// browser jar ensures POST /api/auth/logout still receives its sid to revoke the Valkey session even
// after the access TTL elapses. On a grace-window hit the refresh cookie is left untouched so a
// concurrent tab never overwrites the newer rotated token. On a best-effort fallback, stale refresh
// and hint cookies are cleared.
export function setSessionCookies(
  response: NextResponse,
  issued: IssuedSession,
  config: SessionConfig,
  secure: boolean,
): void {
  const tokenCookieMaxAge =
    issued.refreshToken || issued.grace ? config.idleTimeoutSeconds : issued.ttlSeconds;
  response.cookies.set(TOKEN_COOKIE_NAME, issued.token, buildTokenCookieOptions(tokenCookieMaxAge, secure));
  if (issued.refreshToken) {
    response.cookies.set(
      REFRESH_COOKIE_NAME,
      issued.refreshToken,
      buildRefreshCookieOptions(config.idleTimeoutSeconds, secure),
    );
    response.cookies.set(SESSION_HINT_COOKIE_NAME, "1", buildHintCookieOptions(config.idleTimeoutSeconds, secure));
  } else if (issued.grace) {
    response.cookies.set(SESSION_HINT_COOKIE_NAME, "1", buildHintCookieOptions(config.idleTimeoutSeconds, secure));
  } else if (issued.fallback) {
    clearRefreshCookies(response, secure);
  }
}

// A cookie is cleared only by a Set-Cookie with the path it was set with.
export function clearRefreshCookies(response: NextResponse, secure: boolean): void {
  response.cookies.set(REFRESH_COOKIE_NAME, "", buildClearedCookieOptions(secure, REFRESH_COOKIE_PATH));
  response.cookies.set(SESSION_HINT_COOKIE_NAME, "", buildClearedCookieOptions(secure, "/"));
}

export type RefreshOutcome =
  | { kind: "disabled" }
  | { kind: "unavailable" }
  | { kind: "invalid" }
  | { kind: "ok"; issued: IssuedSession; expiresAt: Date };

// Exchanges the single-use refresh cookie for a new access cookie and a rotated refresh token.
export async function refreshSession(
  request: { cookies: { get(name: string): { value: string } | undefined } },
  config: SessionConfig,
): Promise<RefreshOutcome> {
  if (!refreshEnabled(config)) {
    return { kind: "disabled" };
  }
  const store = resolveSessionStore(config);
  if (!store) {
    return { kind: "disabled" };
  }

  const refreshToken = request.cookies.get(REFRESH_COOKIE_NAME)?.value;
  if (!refreshToken) {
    return { kind: "invalid" };
  }

  try {
    const result = await store.refresh(refreshToken, {
      idleSeconds: config.idleTimeoutSeconds,
      maxAgeSeconds: config.maxAgeSeconds,
    });
    if (!result.ok) {
      if (result.reason === "reused" && result.sid) {
        console.warn(`hibernator-ui: refresh token reuse detected sid=${result.sid}`);
      } else {
        const sid = parseRefreshTokenSid(refreshToken);
        console.warn(sid ? `hibernator-ui: refresh denied sid=${sid}` : "hibernator-ui: refresh denied");
      }
      return { kind: "invalid" };
    }
    const { token, ttlSeconds } = await issueSession(result.identity, config, result.sid);
    const { expiresAt } = await readSession(token, config);
    const issued: IssuedSession = result.refreshToken
      ? { token, ttlSeconds, refreshToken: result.refreshToken }
      : { token, ttlSeconds, grace: true };
    return { kind: "ok", issued, expiresAt };
  } catch (err) {
    if (err instanceof SessionStoreUnavailableError) {
      console.error("hibernator-ui: session store unavailable during refresh");
      return { kind: "unavailable" };
    }
    throw err;
  }
}
