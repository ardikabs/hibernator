import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

import {
  UserIdentityBadge,
  buildUserIdentityDetails,
} from "@/components/user-identity-badge";
import type { DashboardPrincipal } from "@/components/dashboard-shell";

const PRINCIPAL: DashboardPrincipal = {
  subject: "github:alice",
  email: "alice@example.com",
  groups: ["team:org/platform", "org:org"],
};

describe("UserIdentityBadge", () => {
  it("renders an expandable trigger button closed by default", () => {
    const html = renderToStaticMarkup(<UserIdentityBadge principal={PRINCIPAL} />);

    const button = /<button[^>]*>/.exec(html)?.[0] ?? "";
    expect(button).toContain('type="button"');
    expect(button).toContain('aria-expanded="false"');
    expect(html).toContain("alice@example.com");
    expect(html).not.toContain("user-identity__card");
  });

  it("falls back to subject when email is absent", () => {
    const html = renderToStaticMarkup(
      <UserIdentityBadge principal={{ subject: "github:bob", groups: [] }} />,
    );
    expect(html).toContain("github:bob");
  });

  it("renders email, username, roles loading state, and groups when opened", () => {
    const html = renderToStaticMarkup(
      <UserIdentityBadge principal={PRINCIPAL} initialOpen />,
    );

    expect(html).toContain("user-identity__card");
    expect(html).toContain("alice@example.com");
    expect(html).toContain("github:alice");
    expect(html).toContain("team:org/platform");
    expect(html).toContain("org:org");
    expect(html).toContain("Loading");
  });

  it("renders honest empty states when email and groups are missing", () => {
    const html = renderToStaticMarkup(
      <UserIdentityBadge principal={{ subject: "dev-user", groups: [] }} initialOpen />,
    );

    expect(html).toContain("No email");
    expect(html).toContain("dev-user");
    expect(html).toContain("None");
  });
});

describe("buildUserIdentityDetails", () => {
  it("combines principal identity with effective roles from /api/v1/me", () => {
    const details = buildUserIdentityDetails(PRINCIPAL, {
      data: {
        subject: "github:alice",
        email: "alice@example.com",
        groups: ["team:org/platform", "org:org"],
        roles: ["role:admin", "role:readonly"],
        permissions: { rules: [] },
      },
      loading: false,
      error: false,
    });

    expect(details).toEqual({
      email: "alice@example.com",
      username: "github:alice",
      roles: ["role:admin", "role:readonly"],
      rolesState: "ready",
      groups: ["team:org/platform", "org:org"],
    });
  });

  it("reports loading and error states for effective roles", () => {
    expect(
      buildUserIdentityDetails(PRINCIPAL, { data: null, loading: true, error: false }).rolesState,
    ).toBe("loading");

    expect(
      buildUserIdentityDetails(PRINCIPAL, { data: null, loading: false, error: true }).rolesState,
    ).toBe("error");
  });
});
