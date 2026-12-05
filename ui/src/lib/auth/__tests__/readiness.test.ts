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

  it("never echoes the secret value", () => {
    const problem = sessionConfigProblem({ BFF_SESSION_SECRET: "short-but-secret" });
    expect(problem).not.toContain("short-but-secret");
  });
});
