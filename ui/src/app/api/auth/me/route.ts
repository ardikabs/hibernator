import { NextResponse, type NextRequest } from "next/server";
import { AuthProxyAuthError, AuthProxyConfigError, AuthProxyUnavailableError, resolveAuthProxyVerifier } from "@/lib/auth/auth-proxy";
import { TOKEN_COOKIE_NAME } from "@/lib/auth/cookies";
import { loadSessionConfig, readSession, type SessionPrincipal } from "@/lib/auth/session";
import { resolveSessionStore, SessionStoreUnavailableError } from "@/lib/auth/session-store";
import { sessionStoreUnavailableResponse } from "../session-flow";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

function reply(body: Record<string, unknown>, status: number): Response {
  return NextResponse.json(body, { status, headers: { "Cache-Control": "no-store" } });
}

// The signed-in principal. AuthProxy mode: verified from the request's bearer token alone, with no
// cookie, session store or Set-Cookie. Legacy mode: read from the session cookie
// with the same checks the dashboard applies (a cookie without a sid is refused when server sessions are
// enforced). When server sessions are enforced it also asks the store whether the sid is still live
// (read-only, fail closed with 503); it never refreshes, revokes or sets a cookie.
export async function GET(request: NextRequest): Promise<Response> {
  let verifier;
  try {
    verifier = resolveAuthProxyVerifier();
  } catch (err) {
    if (err instanceof AuthProxyConfigError) {
      console.error(`hibernator-ui: auth proxy misconfigured (${err.name})`);
      return reply({ code: "misconfigured", message: "auth proxy is misconfigured" }, 503);
    }
    throw err;
  }

  if (verifier) {
    try {
      const { subject, email, groups } = await verifier.verify(request.headers);
      return reply({ subject, email, groups }, 200);
    } catch (err) {
      if (err instanceof AuthProxyUnavailableError) {
        return reply({ code: "unavailable", message: "authentication service unavailable" }, 503);
      }
      if (err instanceof AuthProxyAuthError && err.status === 403) {
        return reply({ code: "forbidden" }, 403);
      }
      return reply({ code: "unauthorized" }, 401);
    }
  }

  let config;
  try {
    config = loadSessionConfig();
  } catch {
    return reply({ code: "misconfigured", message: "The session configuration is invalid" }, 503);
  }
  const token = request.cookies.get(TOKEN_COOKIE_NAME)?.value;
  if (!token) {
    return reply({ code: "unauthorized" }, 401);
  }
  let principal: SessionPrincipal;
  try {
    principal = await readSession(token, config);
  } catch {
    return reply({ code: "unauthorized" }, 401);
  }
  const store = config.enforceServerSession ? resolveSessionStore(config) : null;
  if (store && principal.sid) {
    try {
      if (!(await store.exists(principal.sid))) {
        return reply({ code: "unauthorized" }, 401);
      }
    } catch (err) {
      if (err instanceof SessionStoreUnavailableError) {
        return sessionStoreUnavailableResponse();
      }
      throw err;
    }
  }
  const { subject, email, groups } = principal;
  return reply({ subject, email, groups }, 200);
}
