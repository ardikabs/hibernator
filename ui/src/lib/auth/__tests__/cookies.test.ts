import { describe, expect, it } from "vitest";
import {
  REFRESH_COOKIE_NAME,
  AUTH_COOKIE_PATH,
  LEGACY_REFRESH_COOKIE_PATH,
  SESSION_HINT_COOKIE_NAME,
  TOKEN_COOKIE_NAME,
  buildClearedCookieOptions,
  buildHintCookieOptions,
  buildRefreshCookieOptions,
  buildTokenCookieOptions,
  legacyRefreshCookiePaths,
  refreshCookiePath,
} from "@/lib/auth/cookies";

describe("cookie names and paths", () => {
  it("are fixed", () => {
    expect(TOKEN_COOKIE_NAME).toBe("hibernator_token");
    expect(REFRESH_COOKIE_NAME).toBe("hibernator_refresh");
    expect(SESSION_HINT_COOKIE_NAME).toBe("hibernator_session_hint");
    expect(AUTH_COOKIE_PATH).toBe("/api/auth");
    expect(LEGACY_REFRESH_COOKIE_PATH).toBe("/api/auth/refresh");
  });
});

describe("buildRefreshCookieOptions", () => {
  it("is httpOnly, lax, scoped to the auth routes and lives for the idle timeout", () => {
    expect(buildRefreshCookieOptions(1800, true)).toEqual({
      httpOnly: true,
      sameSite: "lax",
      path: "/api/auth",
      secure: true,
      maxAge: 1800,
    });
  });

  it("follows the secure flag", () => {
    expect(buildRefreshCookieOptions(1800, false).secure).toBe(false);
  });

  it("is prefixed with the base path", () => {
    expect(buildRefreshCookieOptions(1800, true, "/hibernator")).toEqual({
      httpOnly: true,
      sameSite: "lax",
      path: "/hibernator/api/auth",
      secure: true,
      maxAge: 1800,
    });
  });
});

describe("refreshCookiePath and legacyRefreshCookiePaths", () => {
  it("builds the path for an empty and a prefixed base", () => {
    expect(refreshCookiePath("")).toBe("/api/auth");
    expect(refreshCookiePath()).toBe("/api/auth");
    expect(refreshCookiePath("/hibernator")).toBe("/hibernator/api/auth");
  });

  it("ignores an unsafe prefix", () => {
    expect(refreshCookiePath("/a b")).toBe("/api/auth");
    expect(refreshCookiePath("/../x")).toBe("/api/auth");
    expect(refreshCookiePath("//evil")).toBe("/api/auth");
  });

  it("lists the old default path, plus the prefixed one under a base path", () => {
    expect(legacyRefreshCookiePaths("")).toEqual(["/api/auth/refresh"]);
    expect(legacyRefreshCookiePaths("/hibernator")).toEqual(["/api/auth/refresh", "/hibernator/api/auth/refresh"]);
  });
});

describe("buildHintCookieOptions", () => {
  it("is readable by page script, lax, site-wide and lives for the idle timeout", () => {
    expect(buildHintCookieOptions(1800, true)).toEqual({
      httpOnly: false,
      sameSite: "lax",
      path: "/",
      secure: true,
      maxAge: 1800,
    });
  });

  it("follows the secure flag", () => {
    expect(buildHintCookieOptions(1800, false).secure).toBe(false);
  });
});

describe("buildClearedCookieOptions", () => {
  it("clears at the root path by default, as before", () => {
    expect(buildClearedCookieOptions(true)).toEqual({
      httpOnly: true,
      sameSite: "lax",
      path: "/",
      secure: true,
      maxAge: 0,
    });
  });

  it("clears at the path the cookie was set with", () => {
    expect(buildClearedCookieOptions(false, LEGACY_REFRESH_COOKIE_PATH)).toMatchObject({
      path: "/api/auth/refresh",
      secure: false,
      maxAge: 0,
    });
  });
});

describe("buildTokenCookieOptions", () => {
  it("is unchanged", () => {
    expect(buildTokenCookieOptions(300, true)).toEqual({
      httpOnly: true,
      sameSite: "lax",
      path: "/",
      secure: true,
      maxAge: 300,
    });
  });
});
