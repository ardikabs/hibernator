import { vi } from "vitest";
import { SessionStoreUnavailableError, type SessionStore } from "@/lib/auth/session-store";

export const SESSION_SECRET = "route-test-secret-route-test-secret-0123456789";
export const PUBLIC_ORIGIN = "https://console.example.test";

export interface ParsedCookie {
  value: string;
  path?: string;
  maxAge?: number;
  httpOnly: boolean;
}

// Parses every Set-Cookie header of a response, keyed by cookie name plus path, because a cookie is
// cleared only by a header with the path it was set with.
export function parseSetCookies(response: Response): Record<string, ParsedCookie> {
  const parsed: Record<string, ParsedCookie> = {};
  for (const header of response.headers.getSetCookie()) {
    const [pair, ...attrs] = header.split(";").map((part) => part.trim());
    const eq = pair.indexOf("=");
    const name = pair.slice(0, eq);
    const cookie: ParsedCookie = { value: decodeURIComponent(pair.slice(eq + 1)), httpOnly: false };
    for (const attr of attrs) {
      const lower = attr.toLowerCase();
      if (lower === "httponly") {
        cookie.httpOnly = true;
      } else if (lower.startsWith("path=")) {
        cookie.path = attr.slice(5);
      } else if (lower.startsWith("max-age=")) {
        cookie.maxAge = Number(attr.slice(8));
      }
    }
    parsed[`${name} ${cookie.path ?? ""}`.trim()] = cookie;
  }
  return parsed;
}

export function cookieNames(response: Response): string[] {
  return [...new Set(Object.keys(parseSetCookies(response)).map((key) => key.split(" ")[0]))].sort();
}

export function refreshModeEnv(opts: { enforce?: boolean } = {}): void {
  vi.stubEnv("BFF_SESSION_SECRET", SESSION_SECRET);
  vi.stubEnv("BFF_VALKEY_ADDR", "valkey.test:6379");
  vi.stubEnv("BFF_ENFORCE_SERVER_SESSION", opts.enforce ? "true" : "");
  vi.stubEnv("BFF_COOKIE_SECURE", "false");
  vi.stubEnv("BFF_PUBLIC_URL", PUBLIC_ORIGIN);
}

export function fixedModeEnv(): void {
  vi.stubEnv("BFF_SESSION_SECRET", SESSION_SECRET);
  vi.stubEnv("BFF_VALKEY_ADDR", "");
  vi.stubEnv("BFF_ENFORCE_SERVER_SESSION", "");
  vi.stubEnv("BFF_COOKIE_SECURE", "false");
  vi.stubEnv("BFF_PUBLIC_URL", PUBLIC_ORIGIN);
}

// A store that behaves as an unreachable Valkey does.
export function unavailableStore(): SessionStore {
  const fail = async (): Promise<never> => {
    throw new SessionStoreUnavailableError();
  };
  return { create: fail, refresh: fail, revoke: fail, exists: fail };
}

// Asserts the refresh cookie is expired on the current path and on every path older builds used.
export function expectRefreshCleared(
  cookies: Record<string, ParsedCookie>,
  expectPaths: string[] = ["/api/auth", "/api/auth/refresh"],
): void {
  for (const path of expectPaths) {
    const cookie = cookies[`hibernator_refresh ${path}`];
    if (!cookie || cookie.maxAge !== 0 || cookie.value !== "") {
      throw new Error(`hibernator_refresh not cleared on ${path}: ${JSON.stringify(Object.keys(cookies))}`);
    }
  }
}
