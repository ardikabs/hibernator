import { describe, expect, it } from "vitest";
import { sessionConfigProblem } from "@/lib/auth/readiness";

const SECRET = "s".repeat(32);

describe("sessionConfigProblem", () => {
  it("reports nothing for a usable session configuration", () => {
    expect(sessionConfigProblem({ BFF_SESSION_SECRET: SECRET })).toBeNull();
  });

  it("names the variable when the session secret is missing, blank or too short", () => {
    for (const env of [{}, { BFF_SESSION_SECRET: "   " }, { BFF_SESSION_SECRET: "too-short" }]) {
      expect(sessionConfigProblem(env)).toMatch(/BFF_SESSION_SECRET/);
    }
  });

  it("reports an unusable session TTL", () => {
    expect(sessionConfigProblem({ BFF_SESSION_SECRET: SECRET, BFF_SESSION_TTL_SECONDS: "abc" })).toMatch(
      /BFF_SESSION_TTL_SECONDS/,
    );
  });

  it("reports invalid refresh settings, naming the variable and never its value", () => {
    const base = { BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: "redis://user:hunter2@valkey:6379" };
    const problem = sessionConfigProblem({ ...base, BFF_SESSION_MAX_AGE_SECONDS: "9999999" });
    expect(problem).toMatch(/BFF_SESSION_MAX_AGE_SECONDS/);
    expect(problem).not.toContain("9999999");
    expect(sessionConfigProblem({ ...base, BFF_SESSION_IDLE_TIMEOUT_SECONDS: "10" })).toMatch(
      /BFF_SESSION_IDLE_TIMEOUT_SECONDS/,
    );
    expect(sessionConfigProblem({ ...base, BFF_SESSION_TTL_SECONDS: "86401" })).toMatch(/BFF_SESSION_TTL_SECONDS/);
    const enforceProblem = sessionConfigProblem({ ...base, BFF_ENFORCE_SERVER_SESSION: "definitely" });
    expect(enforceProblem).toMatch(/BFF_ENFORCE_SERVER_SESSION/);
    expect(enforceProblem).not.toContain("definitely");
  });

  it("accepts a valid refresh configuration and never echoes the Valkey address", () => {
    const env = { BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: "redis://user:hunter2@valkey:6379" };
    expect(sessionConfigProblem(env)).toBeNull();
    expect(sessionConfigProblem({ ...env, BFF_SESSION_MAX_AGE_SECONDS: "x" })).not.toContain("hunter2");
  });

  it("reports a malformed Valkey address by variable name, never its value", () => {
    const problem = sessionConfigProblem({
      BFF_SESSION_SECRET: SECRET,
      BFF_VALKEY_ADDR: "http://bff:hunter2@badhost.example:6379",
    });
    expect(problem).toMatch(/BFF_VALKEY_ADDR/);
    expect(problem).not.toContain("hunter2");
    expect(problem).not.toContain("badhost");
  });

  it("accepts every supported Valkey address form and a blank one", () => {
    for (const addr of ["valkey://u:p@h:6379", "valkeys://u:p@h:6380", "redis://h:6379", "rediss://h:6380", "u:p@h:6379", "h:6379", "", "  "]) {
      expect(sessionConfigProblem({ BFF_SESSION_SECRET: SECRET, BFF_VALKEY_ADDR: addr })).toBeNull();
    }
  });

  it("never echoes the secret value", () => {
    const problem = sessionConfigProblem({ BFF_SESSION_SECRET: "short-but-secret" });
    expect(problem).not.toContain("short-but-secret");
  });
});
