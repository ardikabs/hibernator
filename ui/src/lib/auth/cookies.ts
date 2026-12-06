import type { OAuthProvider } from "@/lib/auth/providers";

export const TOKEN_COOKIE_NAME = "hibernator_token";
export const REFRESH_COOKIE_NAME = "hibernator_refresh";
export const SESSION_HINT_COOKIE_NAME = "hibernator_session_hint";
// The refresh cookie is sent to this route only.
export const REFRESH_COOKIE_PATH = "/api/auth/refresh";
export const OAUTH_STATE_COOKIE_NAME = "hibernator_oauth_state";
export const OAUTH_STATE_TTL_SECONDS = 300;

export interface CookieOptions {
  httpOnly: boolean;
  sameSite: "lax";
  path: string;
  secure: boolean;
  maxAge: number;
}

export function isSecureCookie(env: NodeJS.ProcessEnv = process.env): boolean {
  if (env.BFF_COOKIE_SECURE === "true") {
    return true;
  }
  if (env.BFF_COOKIE_SECURE === "false") {
    return false;
  }
  return env.NODE_ENV === "production";
}

export function buildTokenCookieOptions(ttlSeconds: number, secure = isSecureCookie()): CookieOptions {
  return {
    httpOnly: true,
    sameSite: "lax",
    path: "/",
    secure,
    maxAge: ttlSeconds,
  };
}

export function buildOAuthStateCookieOptions(secure = isSecureCookie()): CookieOptions {
  return {
    httpOnly: true,
    sameSite: "lax",
    path: "/",
    secure,
    maxAge: OAUTH_STATE_TTL_SECONDS,
  };
}

export function buildRefreshCookieOptions(idleSeconds: number, secure = isSecureCookie()): CookieOptions {
  return {
    httpOnly: true,
    sameSite: "lax",
    path: REFRESH_COOKIE_PATH,
    secure,
    maxAge: idleSeconds,
  };
}

// The hint holds no secret. Page scripts and the layout read it to learn that a refresh is worth trying.
export function buildHintCookieOptions(idleSeconds: number, secure = isSecureCookie()): CookieOptions {
  return {
    httpOnly: false,
    sameSite: "lax",
    path: "/",
    secure,
    maxAge: idleSeconds,
  };
}

// A cookie is cleared only by a Set-Cookie with the path it was set with.
export function buildClearedCookieOptions(secure = isSecureCookie(), path = "/"): CookieOptions {
  return {
    httpOnly: true,
    sameSite: "lax",
    path,
    secure,
    maxAge: 0,
  };
}

export function sanitizeReturnTo(raw?: string | null): string {
  if (!raw) {
    return "/";
  }
  const trimmed = raw.trim();
  if (!trimmed.startsWith("/")) {
    return "/";
  }
  if (trimmed.startsWith("//") || trimmed.startsWith("/\\") || trimmed.includes("\\")) {
    return "/";
  }
  for (let i = 0; i < trimmed.length; i += 1) {
    const code = trimmed.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) {
      return "/";
    }
  }
  // Browsers collapse dot segments (including %2e), so "/.//host" ends up as the
  // path "//host", which a redirect target could be read as another site. Resolve
  // it the way a browser would and require the result to stay a plain path.
  const base = "http://returnto.invalid";
  let resolved: URL;
  try {
    resolved = new URL(trimmed, base);
  } catch {
    return "/";
  }
  if (resolved.origin !== base || resolved.pathname.startsWith("//")) {
    return "/";
  }
  return trimmed;
}

// buildDevLoginHref returns the dev sign-in link for one configured user, with
// returnTo sanitized the same way as the OAuth links.
export function buildDevLoginHref(subject: string, returnTo?: string | null): string {
  const base = `/api/auth/login/dev?user=${encodeURIComponent(subject)}`;
  const safe = sanitizeReturnTo(returnTo);
  return safe === "/" ? base : `${base}&returnTo=${encodeURIComponent(safe)}`;
}

// buildLoginHref returns the Sign In link for a provider. The login route
// re-sanitizes returnTo before storing it in the OAuth state cookie; sanitizing
// here as well keeps a hostile current URL out of the rendered link.
export function buildLoginHref(provider: OAuthProvider, returnTo?: string | null): string {
  const base = `/api/auth/login/${provider}`;
  const safe = sanitizeReturnTo(returnTo);
  return safe === "/" ? base : `${base}?returnTo=${encodeURIComponent(safe)}`;
}
