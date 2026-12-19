import { NextResponse, type NextRequest } from "next/server";
import { loadAuthProxyConfig } from "@/lib/auth/auth-proxy";
import { resolveBasePath, withBasePath } from "@/lib/base-path";
import { endLegacySession, isAuthProxyMode } from "../session-flow";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

function noStore<T extends Response>(response: T): T {
  response.headers.set("Cache-Control", "no-store");
  return response;
}

// In AuthProxy mode there is no BFF session: sign-out is the proxy's logout endpoint and no cookie
// is touched.
function authProxyLogoutUrl(): string | Response {
  try {
    const config = loadAuthProxyConfig();
    if (config) {
      return config.logoutUrl;
    }
  } catch {
    // fall through to the misconfigured answer
  }
  return noStore(
    NextResponse.json({ code: "misconfigured", message: "The auth proxy configuration is invalid" }, { status: 503 }),
  );
}

// GET navigates (302), POST answers the URL to navigate to. Both tear the session down the same way.
function rootRedirect(root: string): Response {
  return noStore(new NextResponse(null, { status: 302, headers: { Location: root } }));
}

async function logout(request: NextRequest, mode: "redirect" | "json"): Promise<Response> {
  const root = withBasePath("/", resolveBasePath(request.headers));
  // A cross-site navigation (e.g. an image or link on another site) must not end the session.
  if (mode === "redirect" && request.headers.get("sec-fetch-site") === "cross-site") {
    return rootRedirect(root);
  }
  if (isAuthProxyMode()) {
    const url = authProxyLogoutUrl();
    if (typeof url !== "string") {
      return url;
    }
    return noStore(
      mode === "redirect" ? NextResponse.redirect(url, 302) : NextResponse.json({ redirectUrl: url }, { status: 200 }),
    );
  }
  const response = await endLegacySession(request, () =>
    mode === "redirect"
      ? new NextResponse(null, { status: 302, headers: { Location: root } })
      : NextResponse.json({ redirectUrl: root }, { status: 200 }),
  );
  return noStore(response);
}

export function GET(request: NextRequest): Promise<Response> {
  return logout(request, "redirect");
}

export function POST(request: NextRequest): Promise<Response> {
  return logout(request, "json");
}
