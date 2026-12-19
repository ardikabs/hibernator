import { afterEach, describe, expect, it } from "vitest";
import {
  getClientBasePath,
  normalizeBasePath,
  resolveAssetPrefix,
  resolveBasePath,
  setClientBasePath,
  stripBasePath,
  withBasePath,
} from "@/lib/base-path";

describe("normalizeBasePath", () => {
  it("accepts safe paths and drops the trailing slash", () => {
    expect(normalizeBasePath("/hibernator")).toBe("/hibernator");
    expect(normalizeBasePath("/hibernator/")).toBe("/hibernator");
    expect(normalizeBasePath("/a/b-c_d.e~f")).toBe("/a/b-c_d.e~f");
  });

  it("treats empty, root and nullish as no prefix", () => {
    for (const raw of ["", "/", "  ", null, undefined]) {
      expect(normalizeBasePath(raw)).toBe("");
    }
  });

  it.each(["//evil.com", "/a//b", "/..", "/a/../b", "hibernator", "https://evil.com", "/a b", "/a\\b", "/a?x=1", "/a#x", "/%2e%2e"])(
    "rejects %s",
    (raw) => {
      expect(normalizeBasePath(raw)).toBe("");
    },
  );
});

describe("withBasePath / stripBasePath", () => {
  it("prefixes absolute paths only", () => {
    expect(withBasePath("/api/auth/logout", "/hibernator")).toBe("/hibernator/api/auth/logout");
    expect(withBasePath("/", "/hibernator")).toBe("/hibernator/");
    expect(withBasePath("/api/x", "")).toBe("/api/x");
    expect(withBasePath("//evil.com", "/hibernator")).toBe("//evil.com");
    expect(withBasePath("https://x.test/a", "/hibernator")).toBe("https://x.test/a");
  });

  it("strips the prefix when present", () => {
    expect(stripBasePath("/hibernator/plans/a", "/hibernator")).toBe("/plans/a");
    expect(stripBasePath("/hibernator", "/hibernator")).toBe("/");
    expect(stripBasePath("/plans/a", "/hibernator")).toBe("/plans/a");
    expect(stripBasePath("/hibernatorx", "/hibernator")).toBe("/hibernatorx");
  });
});

const env = (values: Record<string, string>) => values as unknown as NodeJS.ProcessEnv;

describe("resolveBasePath", () => {
  it("prefers the forwarded header over env", () => {
    const headers = new Headers({ "X-Forwarded-Prefix": "/hibernator" });
    expect(resolveBasePath(headers, env({ BFF_BASE_PATH: "/other" }))).toBe("/hibernator");
  });

  it("falls back to env when the header is absent or unsafe", () => {
    expect(resolveBasePath(new Headers(), env({ BFF_BASE_PATH: "/env" }))).toBe("/env");
    expect(resolveBasePath(new Headers({ "X-Forwarded-Prefix": "//evil.com" }), env({ BFF_BASE_PATH: "/env" }))).toBe("/env");
    expect(resolveBasePath(new Headers({ "X-Forwarded-Prefix": "/a/../b" }), env({}))).toBe("");
  });

  it("is empty without header or env", () => {
    expect(resolveBasePath(new Headers(), env({}))).toBe("");
  });
});

describe("client base path", () => {
  afterEach(() => setClientBasePath(""));

  it("stores a normalized value", () => {
    setClientBasePath("/hibernator/");
    expect(getClientBasePath()).toBe("/hibernator");
    setClientBasePath("//evil");
    expect(getClientBasePath()).toBe("");
  });
});

describe("resolveAssetPrefix", () => {
  it("defaults to the fixed /_hibernator namespace", () => {
    expect(resolveAssetPrefix({})).toBe("/_hibernator");
  });

  it("is not affected by BFF_BASE_PATH", () => {
    expect(resolveAssetPrefix({ BFF_BASE_PATH: "/hibernator" })).toBe("/_hibernator");
  });

  it("accepts an override and drops the trailing slash", () => {
    expect(resolveAssetPrefix({ BFF_ASSET_PREFIX: "/assets/h/" })).toBe("/assets/h");
  });

  it.each(["none", "NONE", "", "  "])("disables the prefix for %j", (raw) => {
    expect(resolveAssetPrefix({ BFF_ASSET_PREFIX: raw })).toBe("");
  });

  it.each(["/", "assets", "//evil.com", "/a/../b", "https://evil.com", "/a b", "/a?x=1"])("rejects %s", (raw) => {
    expect(() => resolveAssetPrefix({ BFF_ASSET_PREFIX: raw })).toThrow(/BFF_ASSET_PREFIX/);
  });
});
