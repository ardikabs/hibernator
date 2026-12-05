import { NextResponse, type NextRequest } from "next/server";
import { buildTokenCookieOptions, isSecureCookie, sanitizeReturnTo, TOKEN_COOKIE_NAME } from "@/lib/auth/cookies";
import { findDevLoginUser, loadDevLoginConfig } from "@/lib/auth/dev-login";
import { issueSession, loadSessionConfig } from "@/lib/auth/session";
import { resolvePublicOrigin } from "@/lib/auth/origin";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

// Signs in as one of the users listed in BFF_DEV_LOGIN_USERS. It exists only
// while BFF_DEV_LOGIN=true and answers 404, as if the route were absent, otherwise.
export async function GET(request: NextRequest): Promise<Response> {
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
    const { token, ttlSeconds } = await issueSession(
      { subject: user.subject, groups: user.groups },
      loadSessionConfig(),
    );

    const target = sanitizeReturnTo(request.nextUrl.searchParams.get("returnTo"));
    const response = NextResponse.redirect(new URL(target, resolvePublicOrigin(request.url, request.headers)), 302);
    response.cookies.set(TOKEN_COOKIE_NAME, token, buildTokenCookieOptions(ttlSeconds, isSecureCookie()));
    return response;
  } catch (err) {
    const message = err instanceof Error ? err.message : "Could not sign the session token";
    return NextResponse.json({ code: "dev_login_failed", message }, { status: 500 });
  }
}
