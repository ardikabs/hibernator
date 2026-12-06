import { NextResponse, type NextRequest } from "next/server";
import { PATH_HEADER } from "@/lib/auth/refresh-client";

// A server component cannot read the request path, and the dashboard layout needs it to send an
// expired session to /api/auth/refresh?returnTo=<this page>. This does that and nothing else: no
// authentication, no redirects. It runs only for dashboard pages, never /api/* or static files.
export function middleware(request: NextRequest) {
  const { pathname, searchParams } = request.nextUrl;

  // The router adds _rsc to its payload requests; a bounce must return to the page, not to that.
  const query = new URLSearchParams(searchParams);
  query.delete("_rsc");
  const search = query.toString();

  // Set, not append: a value the client sent itself must never reach the layout.
  const headers = new Headers(request.headers);
  headers.set(PATH_HEADER, search ? `${pathname}?${search}` : pathname);
  return NextResponse.next({ request: { headers } });
}

export const config = {
  matcher: ["/", "/connectors/:path*", "/exceptions/:path*", "/plans/:path*", "/timeline/:path*", "/upcoming/:path*"],
};
