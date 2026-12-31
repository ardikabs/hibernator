import { TOKEN_COOKIE_NAME } from "@/lib/auth/cookies";
import type { FetchLike } from "@/lib/auth/providers";
import type { UpstreamAuth } from "@/lib/proxy/upstream-auth";

export interface ProxyOptions {
  apiUrl: string;
  tokenCookieName?: string;
  fetchFn?: FetchLike;
  // Chooses the credentials sent upstream from the session cookie.
  upstreamAuth: UpstreamAuth;
}

const FORWARDED_REQUEST_HEADERS = ["accept", "content-type", "last-event-id", "cache-control"] as const;

// Statuses that must not carry a body; the Response constructor throws if given one.
// Defence in depth: never let a client-supplied identity or credential header
// reach hibernator-api, whatever the allowlist above is changed to.
function isUntrustedHeader(name: string): boolean {
  const n = name.toLowerCase();
  return (
    n === "authorization" ||
    n === "cookie" ||
    n.startsWith("x-forwarded-") ||
    n.startsWith("x-auth-request-") ||
    n.startsWith("x-hibernator-")
  );
}

export function stripUntrusted(headers: Headers): void {
  for (const name of [...headers.keys()]) {
    if (isUntrustedHeader(name)) {
      headers.delete(name);
    }
  }
}

const NULL_BODY_STATUSES = new Set([204, 205, 304]);

// Non-standard "client closed request" status (nginx); nobody reads it, but it
// keeps client aborts out of the 502 upstream-failure path.
const CLIENT_CLOSED_REQUEST = 499;

export function parseCookieValue(cookieHeader: string | null, name: string): string | undefined {
  if (!cookieHeader) {
    return undefined;
  }
  const parts = cookieHeader.split(";");
  for (const part of parts) {
    const eqIndex = part.indexOf("=");
    if (eqIndex === -1) {
      continue;
    }
    const key = part.slice(0, eqIndex).trim();
    if (key !== name) {
      continue;
    }
    const rawVal = part.slice(eqIndex + 1).trim();
    try {
      return decodeURIComponent(rawVal);
    } catch {
      return rawVal;
    }
  }
  return undefined;
}

export function validatePathSegments(segments: string[]): string | null {
  if (segments.length === 0) {
    return null;
  }
  for (const seg of segments) {
    if (!seg || seg === "." || seg === ".." || seg.includes("/") || seg.includes("\\")) {
      return null;
    }
    try {
      const decoded = decodeURIComponent(seg);
      if (!decoded || decoded === "." || decoded === ".." || decoded.includes("/") || decoded.includes("\\")) {
        return null;
      }
    } catch {
      return null;
    }
  }
  return segments.map((seg) => encodeURIComponent(decodeURIComponent(seg))).join("/");
}

export function resolveApiUrl(env: NodeJS.ProcessEnv = process.env): string {
  return (env.HIBERNATOR_API_URL?.trim() || "http://localhost:8090").replace(/\/+$/, "");
}

export async function proxyToApiServer(
  request: Request,
  pathSegments: string[],
  opts: ProxyOptions,
): Promise<Response> {
  const safePath = validatePathSegments(pathSegments);
  if (!safePath) {
    return Response.json(
      { code: "bad_request", message: "invalid API path" },
      { status: 400 },
    );
  }

  const baseUrl = opts.apiUrl.replace(/\/+$/, "");
  const incomingUrl = new URL(request.url);
  const targetUrl = `${baseUrl}/api/v1/${safePath}${incomingUrl.search}`;

  const headers = new Headers();
  for (const headerName of FORWARDED_REQUEST_HEADERS) {
    const value = request.headers.get(headerName);
    if (value) {
      headers.set(headerName, value);
    }
  }

  // Client-supplied Authorization, Cookie and identity headers never pass (only the allow-list
  // above is copied). Credentials come solely from the session cookie, through upstreamAuth.
  const token = parseCookieValue(request.headers.get("cookie"), opts.tokenCookieName ?? TOKEN_COOKIE_NAME);
  let outcome;
  try {
    outcome = await opts.upstreamAuth(token, request);
  } catch {
    // The reason (for example a token file path) stays in the server, not in the response.
    return Response.json(
      { code: "bff_unavailable", message: "the UI server cannot authenticate to hibernator-api" },
      { status: 503 },
    );
  }
  if (!outcome.ok) {
    if (outcome.status === 403) {
      return Response.json(
        { code: "forbidden", message: outcome.message ?? "access denied" },
        { status: 403 },
      );
    }
    return Response.json({ code: "unauthorized", message: "sign in required" }, { status: 401 });
  }
  stripUntrusted(headers);
  for (const [name, value] of Object.entries(outcome.headers)) {
    headers.set(name, value);
  }

  const method = request.method.toUpperCase();
  const hasBody = method !== "GET" && method !== "HEAD";
  const fetchFn = opts.fetchFn ?? fetch;

  const init: RequestInit & { duplex?: "half" } = {
    method,
    headers,
    signal: request.signal,
  };
  if (hasBody && request.body) {
    init.body = request.body;
    init.duplex = "half";
  }

  if (request.signal.aborted) {
    return new Response(null, { status: CLIENT_CLOSED_REQUEST });
  }

  let upstream: Response;
  try {
    upstream = await fetchFn(targetUrl, init);
  } catch (err) {
    // fetch rejects with signal.reason on abort, which is not always an AbortError.
    if (request.signal.aborted || (err instanceof DOMException && err.name === "AbortError")) {
      return new Response(null, { status: CLIENT_CLOSED_REQUEST });
    }
    return Response.json(
      { code: "bad_gateway", message: "failed to reach hibernator-api" },
      { status: 502 },
    );
  }

  const responseHeaders = new Headers();
  const contentType = upstream.headers.get("content-type");
  if (contentType) {
    responseHeaders.set("content-type", contentType);
  }
  const cacheControl = upstream.headers.get("cache-control");
  if (cacheControl) {
    responseHeaders.set("cache-control", cacheControl);
  }
  const contentDisposition = upstream.headers.get("content-disposition");
  if (contentDisposition) {
    responseHeaders.set("content-disposition", contentDisposition);
  }
  const contentTypeOptions = upstream.headers.get("x-content-type-options");
  if (contentTypeOptions) {
    responseHeaders.set("x-content-type-options", contentTypeOptions);
  }

  if (contentType?.toLowerCase().includes("text/event-stream")) {
    responseHeaders.set("cache-control", "no-cache, no-transform");
    responseHeaders.set("x-accel-buffering", "no");
  }

  let body = upstream.body;
  if (NULL_BODY_STATUSES.has(upstream.status)) {
    // Release the upstream connection instead of leaving an unread stream behind.
    void body?.cancel().catch(() => undefined);
    body = null;
  }

  return new Response(body, {
    status: upstream.status,
    statusText: upstream.statusText,
    headers: responseHeaders,
  });
}
