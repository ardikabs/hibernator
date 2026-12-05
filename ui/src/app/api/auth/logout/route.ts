import { NextResponse } from "next/server";
import { buildClearedCookieOptions, isSecureCookie, TOKEN_COOKIE_NAME } from "@/lib/auth/cookies";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

// The session cookie is private to the BFF, so signing out just clears it.
export async function POST(): Promise<Response> {
  const response = new NextResponse(null, { status: 204 });
  response.cookies.set(TOKEN_COOKIE_NAME, "", buildClearedCookieOptions(isSecureCookie()));
  return response;
}
