import { describe, expect, it } from "vitest";
import { buildDevLoginHref } from "@/lib/auth/cookies";
import { findDevLoginUser, loadDevLoginConfig } from "@/lib/auth/dev-login";

function env(values: Record<string, string>): NodeJS.ProcessEnv {
  return { NODE_ENV: "development", ...values } as NodeJS.ProcessEnv;
}

describe("loadDevLoginConfig", () => {
  it("is off unless BFF_DEV_LOGIN is exactly true", () => {
    expect(loadDevLoginConfig(env({}))).toBeNull();
    expect(loadDevLoginConfig(env({ BFF_DEV_LOGIN_USERS: "github:alice" }))).toBeNull();
    for (const value of ["1", "yes", "TRUE", "false", ""]) {
      expect(loadDevLoginConfig(env({ BFF_DEV_LOGIN: value, BFF_DEV_LOGIN_USERS: "github:alice" })), value).toBeNull();
    }
  });

  it("parses users, with optional groups after =", () => {
    const config = loadDevLoginConfig(
      env({
        BFF_DEV_LOGIN: "true",
        BFF_DEV_LOGIN_USERS: " github:demo-admin , github:alice=team:acme/dev|org:acme ,gitlab:bob=group:infra/sre",
      }),
    );
    expect(config?.users).toEqual([
      { subject: "github:demo-admin", groups: [] },
      { subject: "github:alice", groups: ["team:acme/dev", "org:acme"] },
      { subject: "gitlab:bob", groups: ["group:infra/sre"] },
    ]);
  });

  it("keeps the first of a repeated subject", () => {
    const config = loadDevLoginConfig(
      env({ BFF_DEV_LOGIN: "true", BFF_DEV_LOGIN_USERS: "github:alice=org:a,github:alice=org:b" }),
    );
    expect(config?.users).toEqual([{ subject: "github:alice", groups: ["org:a"] }]);
  });

  it("refuses to run in production, even when asked", () => {
    expect(() =>
      loadDevLoginConfig(env({ NODE_ENV: "production", BFF_DEV_LOGIN: "true", BFF_DEV_LOGIN_USERS: "github:alice" })),
    ).toThrow(/production/i);
  });

  it("does not complain about production when dev login is off", () => {
    expect(loadDevLoginConfig(env({ NODE_ENV: "production" }))).toBeNull();
  });

  it("requires at least one user instead of inventing one", () => {
    expect(() => loadDevLoginConfig(env({ BFF_DEV_LOGIN: "true" }))).toThrow(/BFF_DEV_LOGIN_USERS/);
    expect(() => loadDevLoginConfig(env({ BFF_DEV_LOGIN: "true", BFF_DEV_LOGIN_USERS: " , " }))).toThrow(
      /BFF_DEV_LOGIN_USERS/,
    );
  });

  it("rejects subjects that are not provider:name", () => {
    for (const bad of ["alice", "github:", ":alice", "github:al ice", "GitHub:alice"]) {
      expect(
        () => loadDevLoginConfig(env({ BFF_DEV_LOGIN: "true", BFF_DEV_LOGIN_USERS: bad })),
        bad,
      ).toThrow(/subject/i);
    }
  });
});

describe("findDevLoginUser", () => {
  const config = { users: [{ subject: "github:alice", groups: ["org:acme"] }] };

  it("finds a configured user by exact subject", () => {
    expect(findDevLoginUser(config, "github:alice")).toEqual({ subject: "github:alice", groups: ["org:acme"] });
  });

  it("never invents a user that was not configured", () => {
    expect(findDevLoginUser(config, "github:mallory")).toBeUndefined();
    expect(findDevLoginUser(config, "GITHUB:ALICE")).toBeUndefined();
    expect(findDevLoginUser(config, "")).toBeUndefined();
  });
});

describe("buildDevLoginHref", () => {
  it("carries the user and a sanitized returnTo", () => {
    expect(buildDevLoginHref("github:alice", "/plans/team-a/db?tab=logs")).toBe(
      "/api/auth/login/dev?user=github%3Aalice&returnTo=%2Fplans%2Fteam-a%2Fdb%3Ftab%3Dlogs",
    );
    expect(buildDevLoginHref("github:alice", "/")).toBe("/api/auth/login/dev?user=github%3Aalice");
    expect(buildDevLoginHref("github:alice", "//evil.example.com")).toBe("/api/auth/login/dev?user=github%3Aalice");
  });
});
