import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh: () => {} }) }));

import { ReloadPageButton, SignInAgainButton, SignOutButton, navigateToLogout } from "@/components/sign-out-button";

describe("navigateToLogout", () => {
  it("navigates top-level to the logout endpoint under the base path", () => {
    const assign = vi.fn();
    navigateToLogout("/hibernator", assign);
    expect(assign).toHaveBeenCalledWith("/hibernator/api/auth/logout");
  });

  it("uses the bare path without a base path", () => {
    const assign = vi.fn();
    navigateToLogout("", assign);
    expect(assign).toHaveBeenCalledWith("/api/auth/logout");
  });
});

describe("buttons", () => {
  it("render their labels", () => {
    expect(renderToStaticMarkup(<SignInAgainButton />)).toContain("Sign in again");
    expect(renderToStaticMarkup(<SignOutButton />)).toContain("Sign out");
  });

  it("ReloadPageButton still renders", () => {
    expect(renderToStaticMarkup(<ReloadPageButton />)).toContain("Reload");
  });
});
