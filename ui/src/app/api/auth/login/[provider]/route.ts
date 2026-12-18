import crypto from "node:crypto";
import { NextResponse, type NextRequest } from "next/server";
import {
  buildOAuthStateCookieOptions,
  isSecureCookie,
  OAUTH_STATE_COOKIE_NAME,
  sanitizeReturnTo,
} from "@/lib/auth/cookies";
import { buildCallbackUrl } from "@/lib/auth/origin";
import {
  buildAuthorizationUrl,
  getEnabledProviders,
  isSupportedProvider,
  loadOAuthConfigFromEnv,
} from "@/lib/auth/providers";

import { authProxyDisabledResponse, isAuthProxyMode } from "../../session-flow";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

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

  const oauthConfig = loadOAuthConfigFromEnv();
  const enabled = getEnabledProviders(oauthConfig);
  if (!enabled.includes(provider)) {
    return NextResponse.json(
      { code: "provider_not_configured", message: `OAuth provider ${provider} is not configured` },
      { status: 400 },
    );
  }

  const state = crypto.randomBytes(32).toString("hex");
  const returnTo = sanitizeReturnTo(request.nextUrl.searchParams.get("returnTo"));
  const callbackUrl = buildCallbackUrl(request.url, request.headers, provider);
  const authorizeUrl = buildAuthorizationUrl(provider, oauthConfig, state, callbackUrl);

  const response = NextResponse.redirect(authorizeUrl, 302);
  response.cookies.set(
    OAUTH_STATE_COOKIE_NAME,
    JSON.stringify({ state, provider, returnTo }),
    buildOAuthStateCookieOptions(isSecureCookie()),
  );
  return response;
}
