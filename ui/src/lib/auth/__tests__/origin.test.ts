import { describe, expect, it } from "vitest";
import { buildCallbackUrl, resolvePublicOrigin } from "@/lib/auth/origin";

const INTERNAL_URL = "http://0.0.0.0:3000/api/auth/login/github";

function headers(values: Record<string, string>): Headers {
  return new Headers(values);
}

describe("resolvePublicOrigin", () => {
  it("prefers BFF_PUBLIC_URL over any request header", () => {
    const origin = resolvePublicOrigin(
      INTERNAL_URL,
      headers({ "x-forwarded-proto": "https", "x-forwarded-host": "evil.example.com", host: "evil.example.com" }),
      { NODE_ENV: "test", BFF_PUBLIC_URL: " https://hibernator.example.com/ " },
    );
    expect(origin).toBe("https://hibernator.example.com");
  });

  it("uses X-Forwarded-Proto and X-Forwarded-Host behind an ingress", () => {
    const origin = resolvePublicOrigin(
      INTERNAL_URL,
      headers({ "x-forwarded-proto": "https", "x-forwarded-host": "hibernator.example.com", host: "0.0.0.0:3000" }),
      {} as NodeJS.ProcessEnv,
    );
    expect(origin).toBe("https://hibernator.example.com");
  });

  it("takes the first value of comma-separated forwarded lists", () => {
    const origin = resolvePublicOrigin(
      INTERNAL_URL,
      headers({ "x-forwarded-proto": "https, http", "x-forwarded-host": "ui.example.com:8443, proxy.internal" }),
      {} as NodeJS.ProcessEnv,
    );
    expect(origin).toBe("https://ui.example.com:8443");
  });

  it("falls back to the Host header when X-Forwarded-Host is absent", () => {
    const origin = resolvePublicOrigin(
      INTERNAL_URL,
      headers({ "x-forwarded-proto": "https", host: "ui.example.com" }),
      {} as NodeJS.ProcessEnv,
    );
    expect(origin).toBe("https://ui.example.com");
  });

  it("uses the request URL scheme when X-Forwarded-Proto is absent or invalid", () => {
    expect(resolvePublicOrigin(INTERNAL_URL, headers({ host: "ui.example.com" }), {} as NodeJS.ProcessEnv)).toBe(
      "http://ui.example.com",
    );
    expect(
      resolvePublicOrigin(
        INTERNAL_URL,
        headers({ "x-forwarded-proto": "javascript", host: "ui.example.com" }),
        {} as NodeJS.ProcessEnv,
      ),
    ).toBe("http://ui.example.com");
    expect(
      resolvePublicOrigin(
        INTERNAL_URL,
        headers({ "x-forwarded-proto": "HTTPS", host: "ui.example.com" }),
        {} as NodeJS.ProcessEnv,
      ),
    ).toBe("http://ui.example.com");
  });

  it("rejects a forwarded host with path, userinfo, whitespace or other invalid characters", () => {
    const bad = [
      "evil.example.com/path",
      "user@evil.example.com",
      "evil example.com",
      "evil.example.com\\",
      "evil.example.com?x=1",
      "evil.example.com#frag",
      "ui.example.com:99999",
      "ui.example.com:",
      "",
      // Degenerate names the character class alone would let through.
      ".",
      "..",
      "-",
      "a..example.com",
      ".example.com",
      "-a.example.com",
      "a-.example.com",
      "[:]",
      "[]",
      "[.]",
    ];
    for (const host of bad) {
      const origin = resolvePublicOrigin(
        INTERNAL_URL,
        headers({ "x-forwarded-proto": "https", "x-forwarded-host": host, host: "ui.example.com" }),
        {} as NodeJS.ProcessEnv,
      );
      expect(origin, `x-forwarded-host=${JSON.stringify(host)}`).toBe("https://ui.example.com");
    }
  });

  it("falls back to the request URL origin when no usable host header exists", () => {
    expect(resolvePublicOrigin(INTERNAL_URL, headers({}), {} as NodeJS.ProcessEnv)).toBe("http://0.0.0.0:3000");
    expect(
      resolvePublicOrigin(
        INTERNAL_URL,
        headers({ "x-forwarded-host": "a@b", host: "c/d" }),
        {} as NodeJS.ProcessEnv,
      ),
    ).toBe("http://0.0.0.0:3000");
  });

  // redirect_uri must match the provider registration byte for byte, so the
  // same origin has to serialize the same way whatever the proxy sends.
  it("normalizes host case and drops default ports", () => {
    const resolve = (proto: string, host: string) =>
      resolvePublicOrigin(
        INTERNAL_URL,
        headers({ "x-forwarded-proto": proto, "x-forwarded-host": host }),
        {} as NodeJS.ProcessEnv,
      );
    expect(resolve("https", "UI.example.com:443")).toBe("https://ui.example.com");
    expect(resolve("http", "example.com:80")).toBe("http://example.com");
    expect(resolve("https", "ui.example.com:8443")).toBe("https://ui.example.com:8443");
    expect(resolve("http", "example.com:443")).toBe("http://example.com:443");
  });

  it("falls through to the next source when a host passes the pattern but is not a valid URL host", () => {
    expect(
      resolvePublicOrigin(
        INTERNAL_URL,
        headers({ "x-forwarded-proto": "https", "x-forwarded-host": "[1:2]", host: "ui.example.com" }),
        {} as NodeJS.ProcessEnv,
      ),
    ).toBe("https://ui.example.com");
    expect(resolvePublicOrigin(INTERNAL_URL, headers({ host: "[1:2]" }), {} as NodeJS.ProcessEnv)).toBe(
      "http://0.0.0.0:3000",
    );
  });

  it("accepts bracketed IPv6 hosts with ports", () => {
    expect(
      resolvePublicOrigin(INTERNAL_URL, headers({ host: "[::1]:3000" }), {} as NodeJS.ProcessEnv),
    ).toBe("http://[::1]:3000");
  });
});

describe("buildCallbackUrl", () => {
  it("builds the same redirect_uri for login and callback requests", () => {
    const fwd = headers({ "x-forwarded-proto": "https", "x-forwarded-host": "ui.example.com" });
    const env = {} as NodeJS.ProcessEnv;
    const fromLogin = buildCallbackUrl("http://0.0.0.0:3000/api/auth/login/github?returnTo=%2F", fwd, "github", env);
    const fromCallback = buildCallbackUrl(
      "http://0.0.0.0:3000/api/auth/callback/github?code=c&state=s",
      fwd,
      "github",
      env,
    );
    expect(fromLogin).toBe("https://ui.example.com/api/auth/callback/github");
    expect(fromCallback).toBe(fromLogin);
  });
});
