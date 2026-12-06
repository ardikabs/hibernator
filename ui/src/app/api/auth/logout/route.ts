import { NextResponse, type NextRequest } from "next/server";
import { buildClearedCookieOptions, isSecureCookie, TOKEN_COOKIE_NAME } from "@/lib/auth/cookies";
import { loadSessionConfig, readSessionIgnoringExpiry, type SessionConfig } from "@/lib/auth/session";
import { resolveSessionStore, SessionStoreUnavailableError } from "@/lib/auth/session-store";
import { clearRefreshCookies, sessionStoreUnavailableResponse } from "../session-flow";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

// Without a session store the cookie is private to the BFF, so signing out just clears it. With one,
// the session is also revoked, so a copied access cookie lives only until it expires and the refresh
// token stops working at once.
export async function POST(request: NextRequest): Promise<Response> {
  const secure = isSecureCookie();

  // Sign-out must work however the session configuration looks, so a failure to load it only means
  // there is nothing to revoke.
  let config: SessionConfig | undefined;
  try {
    config = loadSessionConfig();
  } catch {
    config = undefined;
  }

  const store = config ? resolveSessionStore(config) : null;
  if (!config || !store) {
    const response = new NextResponse(null, { status: 204 });
    response.cookies.set(TOKEN_COOKIE_NAME, "", buildClearedCookieOptions(secure));
    return response;
  }

  // The refresh cookie is not sent to this path, so the sid comes from the access cookie. An expired
  // one is fine: signing out after the 5 minutes are up must still end the session.
  let sid: string | undefined;
  const accessToken = request.cookies.get(TOKEN_COOKIE_NAME)?.value;
  if (accessToken) {
    try {
      sid = (await readSessionIgnoringExpiry(accessToken, config)).sid;
    } catch {
      sid = undefined;
    }
  }

  let revokeFailed = false;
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

  // The cookies are cleared even when the revoke failed, so the browser is signed out either way.
  // Answer 503 only when server sessions are enforced; in best-effort mode sign-out succeeds cleanly.
  const response =
    revokeFailed && config.enforceServerSession
      ? sessionStoreUnavailableResponse()
      : new NextResponse(null, { status: 204 });
  response.cookies.set(TOKEN_COOKIE_NAME, "", buildClearedCookieOptions(secure));
  clearRefreshCookies(response, secure);
  return response;
}
