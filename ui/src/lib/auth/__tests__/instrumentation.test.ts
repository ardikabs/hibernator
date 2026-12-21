import { afterEach, describe, expect, it, vi } from "vitest";
import { register } from "@/instrumentation";

describe("instrumentation register", () => {
  afterEach(() => vi.unstubAllEnvs());

  it("is a no-op when auth-proxy mode is disabled", async () => {
    vi.stubEnv("NEXT_RUNTIME", "nodejs");
    vi.stubEnv("AUTH_PROXY_ENABLED", "");
    await expect(register()).resolves.toBeUndefined();
  });

  it("throws on invalid config in the node runtime", async () => {
    vi.stubEnv("NEXT_RUNTIME", "nodejs");
    vi.stubEnv("AUTH_PROXY_ENABLED", "true");
    vi.stubEnv("AUTH_PROXY_JWKS_URL", "");
    await expect(register()).rejects.toThrow("AUTH_PROXY_JWKS_URL");
  });

  it("does nothing outside the node runtime", async () => {
    vi.stubEnv("NEXT_RUNTIME", "edge");
    vi.stubEnv("AUTH_PROXY_ENABLED", "true");
    await expect(register()).resolves.toBeUndefined();
  });
});
