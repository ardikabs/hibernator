import { describe, expect, it } from "vitest";
import {
  REFRESH_COOKIE_NAME,
  REFRESH_COOKIE_PATH,
  SESSION_HINT_COOKIE_NAME,
  TOKEN_COOKIE_NAME,
  buildClearedCookieOptions,
  buildHintCookieOptions,
  buildRefreshCookieOptions,
  buildTokenCookieOptions,
} from "@/lib/auth/cookies";

describe("cookie names and paths", () => {
  it("are fixed", () => {
    expect(TOKEN_COOKIE_NAME).toBe("hibernator_token");
    expect(REFRESH_COOKIE_NAME).toBe("hibernator_refresh");
    expect(SESSION_HINT_COOKIE_NAME).toBe("hibernator_session_hint");
    expect(REFRESH_COOKIE_PATH).toBe("/api/auth/refresh");
  });
});

describe("buildRefreshCookieOptions", () => {
  it("is httpOnly, lax, scoped to the refresh route and lives for the idle timeout", () => {
    expect(buildRefreshCookieOptions(1800, true)).toEqual({
      httpOnly: true,
      sameSite: "lax",
      path: "/api/auth/refresh",
      secure: true,
      maxAge: 1800,
    });
  });

  it("follows the secure flag", () => {
    expect(buildRefreshCookieOptions(1800, false).secure).toBe(false);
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
    expect(buildClearedCookieOptions(false, REFRESH_COOKIE_PATH)).toMatchObject({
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
