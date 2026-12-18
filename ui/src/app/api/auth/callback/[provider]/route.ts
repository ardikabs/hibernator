import crypto from "node:crypto";
import { NextResponse, type NextRequest } from "next/server";
import {
  buildClearedCookieOptions,
  isSecureCookie,
  OAUTH_STATE_COOKIE_NAME,
  sanitizeReturnTo,
} from "@/lib/auth/cookies";
import { resolveBasePath } from "@/lib/base-path";
import { loadSessionConfig } from "@/lib/auth/session";
import { SessionStoreUnavailableError } from "@/lib/auth/session-store";
import {
  exchangeCodeForIdentity,
  isSupportedProvider,
  loadOAuthConfigFromEnv,
} from "@/lib/auth/providers";
import { buildCallbackUrl, resolvePublicOrigin } from "@/lib/auth/origin";
import { authProxyDisabledResponse, createSession, isAuthProxyMode, setSessionCookies } from "../../session-flow";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

interface StoredOAuthState {
  state?: string;
  provider?: string;
  returnTo?: string;
}

function timingSafeMatch(a: string, b: string): boolean {
  const bufA = Buffer.from(a, "utf8");
  const bufB = Buffer.from(b, "utf8");
  if (bufA.length === 0 || bufA.length !== bufB.length) {
    return false;
  }
  return crypto.timingSafeEqual(bufA, bufB);
}

export async function GET(
  request: NextRequest,
  context: { params: Promise<{ provider: string }> },
): Promise<Response> {
  if (isAuthProxyMode()) {
    return authProxyDisabledResponse();
  }
  const { provider } = await context.params;
  if (!isSupportedProvider(provider)) {
    return NextResponse.json(
      { code: "not_found", message: `Unsupported OAuth provider: ${provider}` },
      { status: 404 },
    );
  }

  const oauthError = request.nextUrl.searchParams.get("error");
  if (oauthError) {
    const desc = request.nextUrl.searchParams.get("error_description") || oauthError;
    return NextResponse.json(
      { code: "oauth_error", message: desc },
      { status: 400 },
    );
  }

  const code = request.nextUrl.searchParams.get("code") ?? "";
  const returnedState = request.nextUrl.searchParams.get("state") ?? "";
  const rawStateCookie = request.cookies.get(OAUTH_STATE_COOKIE_NAME)?.value;

  const clearStateAndError = (status: number, errCode: string, message: string) => {
    const resp = NextResponse.json({ code: errCode, message }, { status });
    resp.cookies.set(OAUTH_STATE_COOKIE_NAME, "", buildClearedCookieOptions(isSecureCookie()));
    return resp;
  };

  if (!code || !returnedState || !rawStateCookie) {
    return clearStateAndError(400, "invalid_oauth_state", "Missing OAuth2 callback code or state");
  }

  let stored: StoredOAuthState;
  try {
    stored = JSON.parse(rawStateCookie) as StoredOAuthState;
  } catch {
    return clearStateAndError(400, "invalid_oauth_state", "Malformed OAuth2 state cookie");
  }

  if (
    stored.provider !== provider ||
    typeof stored.state !== "string" ||
    !timingSafeMatch(stored.state, returnedState)
  ) {
    return clearStateAndError(400, "invalid_oauth_state", "OAuth2 state mismatch");
  }

  try {
    const oauthConfig = loadOAuthConfigFromEnv();
    const sessionConfig = loadSessionConfig();
    const callbackUrl = buildCallbackUrl(request.url, request.headers, provider);

    // Exchange authorization code for identity and discard provider token immediately.
    const identity = await exchangeCodeForIdentity(provider, oauthConfig, code, callbackUrl);
    const issued = await createSession(identity, sessionConfig);

    const safeReturnTo = sanitizeReturnTo(stored.returnTo);
    const redirectTarget = new URL(safeReturnTo, resolvePublicOrigin(request.url, request.headers));
    const response = NextResponse.redirect(redirectTarget, 302);
    const secure = isSecureCookie();

    response.cookies.set(OAUTH_STATE_COOKIE_NAME, "", buildClearedCookieOptions(secure));
    setSessionCookies(response, issued, sessionConfig, secure, resolveBasePath(request.headers));
    return response;
  } catch (err) {
    if (err instanceof SessionStoreUnavailableError) {
      console.error("hibernator-ui: session store unavailable during sign-in");
      return clearStateAndError(503, "session_store_unavailable", "The session store is unavailable");
    }
    const message = err instanceof Error ? err.message : "OAuth2 callback exchange failed";
    return clearStateAndError(502, "oauth_exchange_failed", message);
  }
}
