import { describe, expect, it } from "vitest";
import { buildLoginHref, sanitizeReturnTo } from "@/lib/auth/cookies";
import {
  buildAuthorizationUrl,
  exchangeCodeForIdentity,
  getEnabledProviders,
  loadOAuthConfigFromEnv,
  type OAuthConfig,
} from "@/lib/auth/providers";

describe("OAuth2 providers and returnTo sanitization", () => {
  const sampleConfig: OAuthConfig = {
    github: {
      clientId: "gh-client",
      clientSecret: "gh-secret",
      baseUrl: "https://github.com",
      apiUrl: "https://api.github.com",
    },
    gitlab: {
      clientId: "gl-client",
      clientSecret: "gl-secret",
      baseUrl: "https://gitlab.example.com",
    },
  };

  it("detects configured providers and builds authorization URLs", () => {
    const envCfg = loadOAuthConfigFromEnv({
      NODE_ENV: "test",
      GITHUB_CLIENT_ID: "gh-id",
      GITHUB_CLIENT_SECRET: "gh-sec",
    });
    expect(getEnabledProviders(envCfg)).toEqual(["github"]);

    const ghUrl = new URL(
      buildAuthorizationUrl("github", sampleConfig, "state-123", "https://ui.example.com/api/auth/callback/github"),
    );
    expect(ghUrl.origin).toBe("https://github.com");
    expect(ghUrl.pathname).toBe("/login/oauth/authorize");
    expect(ghUrl.searchParams.get("client_id")).toBe("gh-client");
    expect(ghUrl.searchParams.get("state")).toBe("state-123");
    expect(ghUrl.searchParams.get("scope")).toContain("read:org");

    const glUrl = new URL(
      buildAuthorizationUrl("gitlab", sampleConfig, "state-456", "https://ui.example.com/api/auth/callback/gitlab"),
    );
    expect(glUrl.origin).toBe("https://gitlab.example.com");
    expect(glUrl.pathname).toBe("/oauth/authorize");
    expect(glUrl.searchParams.get("response_type")).toBe("code");
    expect(glUrl.searchParams.get("scope")).toContain("read_api");
  });

  it("exchanges GitHub code with verified email fallback and normalized org/team groups", async () => {
    const fetchMock: typeof fetch = async (input) => {
      const url = String(input);
      if (url === "https://github.com/login/oauth/access_token") {
        return Response.json({ access_token: "gho_secret_token" });
      }
      if (url === "https://api.github.com/user") {
        return Response.json({ login: "alice", email: null });
      }
      if (url === "https://api.github.com/user/emails") {
        return Response.json([
          { email: "secondary@example.com", primary: false, verified: true },
          { email: "alice@example.com", primary: true, verified: true },
        ]);
      }
      if (url.startsWith("https://api.github.com/user/orgs")) {
        return Response.json([{ login: "acme" }, { login: "platform" }]);
      }
      if (url.startsWith("https://api.github.com/user/teams")) {
        return Response.json([{ slug: "sre", organization: { login: "acme" } }]);
      }
      return new Response("not found", { status: 404 });
    };

    const identity = await exchangeCodeForIdentity(
      "github",
      sampleConfig,
      "code-1",
      "https://ui.example.com/api/auth/callback/github",
      fetchMock,
    );

    expect(identity).toEqual({
      subject: "github:alice",
      email: "alice@example.com",
      groups: ["org:acme", "org:platform", "team:acme/sre"],
    });
    expect(JSON.stringify(identity)).not.toContain("gho_secret_token");
  });

  it("exchanges GitLab code and normalizes nested group full_paths", async () => {
    const fetchMock: typeof fetch = async (input) => {
      const url = String(input);
      if (url === "https://gitlab.example.com/oauth/token") {
        return Response.json({ access_token: "glpat_secret_token" });
      }
      if (url === "https://gitlab.example.com/api/v4/user") {
        return Response.json({ username: "bob", email: "bob@example.com" });
      }
      if (url.startsWith("https://gitlab.example.com/api/v4/groups")) {
        return Response.json([{ full_path: "infra/sre" }, { full_path: "platform" }]);
      }
      return new Response("not found", { status: 404 });
    };

    const identity = await exchangeCodeForIdentity(
      "gitlab",
      sampleConfig,
      "code-2",
      "https://ui.example.com/api/auth/callback/gitlab",
      fetchMock,
    );

    expect(identity).toEqual({
      subject: "gitlab:bob",
      email: "bob@example.com",
      groups: ["group:infra/sre", "group:platform"],
    });
    expect(JSON.stringify(identity)).not.toContain("glpat_secret_token");
  });

  it("blocks open redirects in returnTo", () => {
    expect(sanitizeReturnTo("/plans/team-a/db?tab=logs")).toBe("/plans/team-a/db?tab=logs");
    expect(sanitizeReturnTo(null)).toBe("/");
    expect(sanitizeReturnTo("https://evil.example.com")).toBe("/");
    expect(sanitizeReturnTo("//evil.example.com")).toBe("/");
    expect(sanitizeReturnTo("/\\evil.example.com")).toBe("/");
    expect(sanitizeReturnTo("/ok\r\ninjection")).toBe("/");
  });

  // A browser collapses dot segments, so each of these ends up as a path that
  // starts with "//", which a later redirect could read as another host.
  it("rejects returnTo values whose dot segments collapse to a protocol-relative path", () => {
    expect(sanitizeReturnTo("/.//evil.example.com")).toBe("/");
    expect(sanitizeReturnTo("/a/..//evil.example.com")).toBe("/");
    expect(sanitizeReturnTo("/%2e//evil.example.com")).toBe("/");
    expect(sanitizeReturnTo("/%2E%2E//evil.example.com")).toBe("/");
    expect(sanitizeReturnTo("/./plans/team-a/db")).toBe("/./plans/team-a/db");
    expect(sanitizeReturnTo("/plans/../timeline")).toBe("/plans/../timeline");
  });

  it("carries a sanitized returnTo on Sign In links", () => {
    expect(buildLoginHref("github", "/plans/team-a/db?tab=logs")).toBe(
      "/api/auth/login/github?returnTo=%2Fplans%2Fteam-a%2Fdb%3Ftab%3Dlogs",
    );
    expect(buildLoginHref("gitlab", "/")).toBe("/api/auth/login/gitlab");
    expect(buildLoginHref("gitlab", null)).toBe("/api/auth/login/gitlab");
    expect(buildLoginHref("github", "//evil.example.com")).toBe("/api/auth/login/github");
    expect(buildLoginHref("github", "https://evil.example.com/x")).toBe("/api/auth/login/github");
  });
});
