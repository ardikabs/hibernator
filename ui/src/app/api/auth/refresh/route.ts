import { NextResponse, type NextRequest } from "next/server";
import { isSecureCookie, sanitizeReturnTo } from "@/lib/auth/cookies";
import { resolvePublicOrigin } from "@/lib/auth/origin";
import { resolveBasePath } from "@/lib/base-path";
import { loadSessionConfig, type SessionConfig } from "@/lib/auth/session";
import {
  authProxyDisabledResponse,
  clearRefreshCookies,
  isAuthProxyMode,
  refreshDisabledResponse,
  refreshSession,
  sessionStoreUnavailableResponse,
  setSessionCookies,
} from "../session-flow";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

const REQUESTED_WITH_HEADER = "x-requested-with";
const REQUESTED_WITH_VALUE = "hibernator";

function loadConfigOrFail(): { config: SessionConfig } | { response: NextResponse } {
  try {
    return { config: loadSessionConfig() };
  } catch {
    return {
      response: NextResponse.json(
        { code: "session_misconfigured", message: "The session configuration is invalid" },
        { status: 500 },
      ),
    };
  }
}

function originOf(value: string): string | null {
  try {
    return new URL(value).origin;
  } catch {
    return null;
  }
}

// The refresh cookie is lax, so a browser withholds it from a cross-site POST, but this route also
// refuses a request that a page on another origin could have sent: it needs a header a plain form
// cannot set, an Origin (when the browser sends one) that is this console's, and not a cross-site fetch.
function isForgedRequest(request: NextRequest): boolean {
  if (request.headers.get(REQUESTED_WITH_HEADER) !== REQUESTED_WITH_VALUE) {
    return true;
  }
  if (request.headers.get("sec-fetch-site") === "cross-site") {
    return true;
  }
  const origin = request.headers.get("origin");
  if (origin !== null) {
    const expected = originOf(resolvePublicOrigin(request.url, request.headers));
    if (expected === null || originOf(origin) !== expected) {
      return true;
    }
  }
  return false;
}

// The fetch path: the access cookie is about to expire or already has, and the client asks for a new one.
export async function POST(request: NextRequest): Promise<Response> {
  if (isAuthProxyMode()) {
    return authProxyDisabledResponse();
  }
  const loaded = loadConfigOrFail();
  if ("response" in loaded) {
    return loaded.response;
  }
  const { config } = loaded;
  const secure = isSecureCookie();
  const basePath = resolveBasePath(request.headers);

  if (!config.valkeyAddr) {
    return refreshDisabledResponse();
  }
  if (isForgedRequest(request)) {
    return NextResponse.json({ code: "forbidden", message: "Forbidden" }, { status: 403 });
  }

  const outcome = await refreshSession(request, config);
  switch (outcome.kind) {
    case "disabled":
      return refreshDisabledResponse();
    case "unavailable":
      return sessionStoreUnavailableResponse();
    case "invalid": {
      const response = NextResponse.json({ code: "unauthorized", message: "Session expired" }, { status: 401 });
      clearRefreshCookies(response, secure, basePath);
      return response;
    }
    case "ok": {
      const response = NextResponse.json({ expiresAt: outcome.expiresAt.toISOString() }, { status: 200 });
      setSessionCookies(response, outcome.issued, config, secure, basePath);
      return response;
    }
  }
}

// The page-load bounce: the dashboard layout sends a visitor whose access cookie is gone but whose
// hint cookie remains here, and this sends them back to where they were. A cross-site link can lead
// here, so top-level navigations are allowed without an Origin check; cross-site non-navigation
// requests (e.g. <img src="/api/auth/refresh">) are rejected with 403 and no Set-Cookie headers so
// another site cannot silently clear the visitor's cookies.
export async function GET(request: NextRequest): Promise<Response> {
  if (isAuthProxyMode()) {
    return authProxyDisabledResponse();
  }
  const loaded = loadConfigOrFail();
  if ("response" in loaded) {
    return loaded.response;
  }
  const { config } = loaded;
  if (!config.valkeyAddr) {
    return refreshDisabledResponse();
  }
  if (
    request.headers.get("sec-fetch-site") === "cross-site" &&
    request.headers.get("sec-fetch-mode") !== "navigate"
  ) {
    return NextResponse.json({ code: "forbidden", message: "Forbidden" }, { status: 403 });
  }

  const outcome = await refreshSession(request, config);
  if (outcome.kind === "disabled") {
    return refreshDisabledResponse();
  }
  // When server sessions are enforced, leave cookies alone and answer 503 so the bounce does not
  // loop and the user recovers once the store returns. In best-effort mode (default), clear the
  // refresh and hint cookies and redirect back so the user sees the sign-in card and can sign in
  // with a fixed fallback cookie while the store is down.
  if (outcome.kind === "unavailable" && config.enforceServerSession) {
    return sessionStoreUnavailableResponse();
  }

  const target = new URL(
    sanitizeReturnTo(request.nextUrl.searchParams.get("returnTo")),
    resolvePublicOrigin(request.url, request.headers),
  );
  const response = NextResponse.redirect(target, 302);
  const secure = isSecureCookie();
  const basePath = resolveBasePath(request.headers);
  if (outcome.kind === "ok") {
    setSessionCookies(response, outcome.issued, config, secure, basePath);
  } else {
    clearRefreshCookies(response, secure, basePath);
  }
  return response;
}
