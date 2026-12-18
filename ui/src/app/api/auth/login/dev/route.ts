import { NextResponse, type NextRequest } from "next/server";
import { isSecureCookie, sanitizeReturnTo } from "@/lib/auth/cookies";
import { findDevLoginUser, loadDevLoginConfig } from "@/lib/auth/dev-login";
import { resolveBasePath } from "@/lib/base-path";
import { loadSessionConfig } from "@/lib/auth/session";
import { SessionStoreUnavailableError } from "@/lib/auth/session-store";
import { resolvePublicOrigin } from "@/lib/auth/origin";
import { authProxyDisabledResponse, createSession, isAuthProxyMode, sessionStoreUnavailableResponse, setSessionCookies } from "../../session-flow";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

// Signs in as one of the users listed in BFF_DEV_LOGIN_USERS. It exists only
// while BFF_DEV_LOGIN=true and answers 404, as if the route were absent, otherwise.
export async function GET(request: NextRequest): Promise<Response> {
  if (isAuthProxyMode()) {
    return authProxyDisabledResponse();
  }
  let config;
  try {
    config = loadDevLoginConfig();
  } catch (err) {
    const message = err instanceof Error ? err.message : "Dev login is misconfigured";
    return NextResponse.json({ code: "dev_login_misconfigured", message }, { status: 500 });
  }
  if (!config) {
    return NextResponse.json({ code: "not_found", message: "Not found" }, { status: 404 });
  }

  const subject = request.nextUrl.searchParams.get("user") ?? "";
  const user = findDevLoginUser(config, subject);
  if (!user) {
    return NextResponse.json(
      { code: "unknown_dev_user", message: `${subject || "(none)"} is not listed in BFF_DEV_LOGIN_USERS` },
      { status: 400 },
    );
  }

  try {
    const sessionConfig = loadSessionConfig();
    const issued = await createSession({ subject: user.subject, groups: user.groups }, sessionConfig);

    const target = sanitizeReturnTo(request.nextUrl.searchParams.get("returnTo"));
    const response = NextResponse.redirect(new URL(target, resolvePublicOrigin(request.url, request.headers)), 302);
    setSessionCookies(response, issued, sessionConfig, isSecureCookie(), resolveBasePath(request.headers));
    return response;
  } catch (err) {
    if (err instanceof SessionStoreUnavailableError) {
      console.error("hibernator-ui: session store unavailable during sign-in");
      return sessionStoreUnavailableResponse();
    }
    const message = err instanceof Error ? err.message : "Could not sign the session token";
    return NextResponse.json({ code: "dev_login_failed", message }, { status: 500 });
  }
}
