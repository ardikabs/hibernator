import { NextResponse, type NextRequest } from "next/server";
import {
  buildClearedCookieOptions,
  isSecureCookie,
  buildHintCookieOptions,
  buildRefreshCookieOptions,
  buildTokenCookieOptions,
  REFRESH_COOKIE_NAME,
  legacyRefreshCookiePaths,
  refreshCookiePath,
  SESSION_HINT_COOKIE_NAME,
  TOKEN_COOKIE_NAME,
} from "@/lib/auth/cookies";
import { resolveBasePath } from "@/lib/base-path";
import { authProxyEnabled } from "@/lib/auth/auth-proxy";
import {
  issueSession,
  loadSessionConfig,
  readSession,
  readSessionIgnoringExpiry,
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

// The one place routes ask whether authentication is delegated to the auth proxy. It reads only
// AUTH_PROXY_ENABLED, so it never throws: an invalid proxy config is reported by the routes that need it.
export function isAuthProxyMode(): boolean {
  return authProxyEnabled();
}

// In AuthProxy mode local sign-in, callback and refresh routes answer this and touch no cookie or store.
export function authProxyDisabledResponse(): NextResponse {
  return NextResponse.json(
    { code: "not_found", message: "local sign-in is disabled; authentication is delegated to the auth proxy" },
    { status: 404 },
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
  basePath: string,
): void {
  const tokenCookieMaxAge =
    issued.refreshToken || issued.grace ? config.idleTimeoutSeconds : issued.ttlSeconds;
  response.cookies.set(TOKEN_COOKIE_NAME, issued.token, buildTokenCookieOptions(tokenCookieMaxAge, secure));
  if (issued.refreshToken) {
    response.cookies.set(
      REFRESH_COOKIE_NAME,
      issued.refreshToken,
      buildRefreshCookieOptions(config.idleTimeoutSeconds, secure, basePath),
    );
    response.cookies.set(SESSION_HINT_COOKIE_NAME, "1", buildHintCookieOptions(config.idleTimeoutSeconds, secure));
    appendExpiredRefreshCookies(response, secure, legacyRefreshCookiePaths(basePath));
  } else if (issued.grace) {
    response.cookies.set(SESSION_HINT_COOKIE_NAME, "1", buildHintCookieOptions(config.idleTimeoutSeconds, secure));
  } else if (issued.fallback) {
    clearRefreshCookies(response, secure, basePath);
  }
}

// response.cookies keeps one entry per name and rewrites the Set-Cookie header from it, so a second
// clear of hibernator_refresh on another path has to be appended to the header. Call this after
// every response.cookies.set, which would drop the appended lines.
function appendExpiredRefreshCookies(response: NextResponse, secure: boolean, paths: string[]): void {
  for (const path of paths) {
    response.headers.append(
      "Set-Cookie",
      `${REFRESH_COOKIE_NAME}=; Path=${path}; Max-Age=0; HttpOnly; SameSite=Lax${secure ? "; Secure" : ""}`,
    );
  }
}

// A cookie is cleared only by a Set-Cookie with the path it was set with, so the refresh cookie is
// cleared on the current path and on the paths older builds used.
export function clearRefreshCookies(response: NextResponse, secure: boolean, basePath: string): void {
  response.cookies.set(SESSION_HINT_COOKIE_NAME, "", buildClearedCookieOptions(secure, "/"));
  response.cookies.set(REFRESH_COOKIE_NAME, "", buildClearedCookieOptions(secure, refreshCookiePath(basePath)));
  appendExpiredRefreshCookies(response, secure, legacyRefreshCookiePaths(basePath));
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

// Ends a legacy (non-AuthProxy) session for GET and POST /api/auth/logout. Sign-out must work
// however the session configuration looks, so a config that fails to load only means there is
// nothing to revoke. All three cookies are cleared even when the revoke fails, so the browser is
// signed out either way; the answer is 503 only when server sessions are enforced. The sid comes
// from the access cookie, expired or not; when that yields none, the sid prefix of the refresh
// cookie is used (it is only ever the id to revoke, nothing is refreshed).
export async function endLegacySession(request: NextRequest, onSuccess: () => NextResponse): Promise<NextResponse> {
  const secure = isSecureCookie();

  let config: SessionConfig | undefined;
  try {
    config = loadSessionConfig();
  } catch {
    config = undefined;
  }

  const store = config ? resolveSessionStore(config) : null;
  let revokeFailed = false;
  if (config && store) {
    let sid: string | undefined;
    const accessToken = request.cookies.get(TOKEN_COOKIE_NAME)?.value;
    if (accessToken) {
      try {
        sid = (await readSessionIgnoringExpiry(accessToken, config)).sid;
      } catch {
        sid = undefined;
      }
    }
    sid ??= parseRefreshTokenSid(request.cookies.get(REFRESH_COOKIE_NAME)?.value);

    if (sid) {
      try {
        await store.revoke(sid);
      } catch (err) {
        if (!(err instanceof SessionStoreUnavailableError)) {
          throw err;
        }
        revokeFailed = true;
        console.error(`hibernator-ui: session revoke failed sid=${sid}`);
      }
    }
  }

  const response = revokeFailed && config?.enforceServerSession ? sessionStoreUnavailableResponse() : onSuccess();
  response.cookies.set(TOKEN_COOKIE_NAME, "", buildClearedCookieOptions(secure));
  clearRefreshCookies(response, secure, resolveBasePath(request.headers));
  return response;
}
