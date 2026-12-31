import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { CurrentUserResponse } from "@/lib/api/types";

(globalThis as unknown as { React: typeof React }).React = React;

let mockPathname = "/";
let mockCurrentUser: CurrentUserResponse | null = null;

vi.mock("next/navigation", () => ({
  usePathname: () => mockPathname,
  useRouter: () => ({ refresh: () => {}, push: () => {}, replace: () => {} }),
}));

vi.mock("@/lib/auth/use-current-user", () => ({
  syncCurrentUserSubject: () => {},
  useCurrentUser: () => mockCurrentUser,
  useCurrentUserState: () => ({
    data: mockCurrentUser,
    loading: false,
    error: false,
    retry: () => {},
  }),
}));

import { BasePathProvider } from "@/components/base-path-context";
import { DashboardShell } from "@/components/dashboard-shell";

function renderShell(basePath = "", subject = mockCurrentUser?.subject ?? "github:alice"): string {
  return renderToStaticMarkup(
    <BasePathProvider basePath={basePath}>
      <DashboardShell
        principal={{
          subject,
          email: "alice@example.com",
          groups: ["platform"],
        }}
        basePath={basePath}
      >
        <div>page-content</div>
      </DashboardShell>
    </BasePathProvider>,
  );
}

beforeEach(() => {
  mockPathname = "/";
  mockCurrentUser = null;
});

describe("DashboardShell Audit Trail navigation gating", () => {
  it("hides Audit Trail link while /api/v1/me is loading (null)", () => {
    mockCurrentUser = null;
    const html = renderShell();

    expect(html).toContain("Status Board");
    expect(html).toContain("Exceptions");
    expect(html).not.toContain("Audit Trail");
    expect(html).not.toContain('href="/audit"');
  });

  it("hides Audit Trail link for role:readonly users without audit:get", () => {
    mockCurrentUser = {
      subject: "github:viewer",
      groups: ["viewers"],
      roles: ["role:readonly"],
      permissions: {
        rules: [
          { resource: "statusboard", actions: ["get"], scope: "*/*" },
          { resource: "plans", actions: ["get", "list"], scope: "*/*" },
          { resource: "exceptions", actions: ["get", "list"], scope: "*/*" },
        ],
      },
    };
    const html = renderShell();

    expect(html).toContain("Status Board");
    expect(html).not.toContain("Audit Trail");
    expect(html).not.toContain('href="/audit"');
  });

  it("shows Audit Trail link for role:auditor users with audit:get and marks it active on /audit", () => {
    mockPathname = "/audit";
    mockCurrentUser = {
      subject: "github:auditor",
      groups: ["security"],
      roles: ["role:auditor"],
      permissions: {
        rules: [{ resource: "audit", actions: ["get"], scope: "*/*" }],
      },
    };
    const html = renderShell();

    expect(html).toContain("Audit Trail");
    expect(html).toContain('href="/audit"');
    expect(html).toContain('aria-current="page"');
  });

  it("shows Audit Trail link with basePath prefix for role:admin users", () => {
    mockPathname = "/hibernator/audit";
    mockCurrentUser = {
      subject: "github:admin",
      groups: ["admins"],
      roles: ["role:admin"],
      permissions: {
        rules: [
          { resource: "plans", actions: ["get", "list", "create", "update", "delete"], scope: "*/*" },
          { resource: "audit", actions: ["get"], scope: "*/*" },
        ],
      },
    };
    const html = renderShell("/hibernator");

    expect(html).toContain("Audit Trail");
    expect(html).toContain('href="/hibernator/audit"');
    expect(html).toContain('aria-current="page"');
  });

  it("hides Audit Trail link when cached /me subject does not match the active principal", () => {
    mockCurrentUser = {
      subject: "github:admin",
      groups: ["admins"],
      roles: ["role:admin"],
      permissions: {
        rules: [{ resource: "audit", actions: ["get"], scope: "*/*" }],
      },
    };
    const html = renderShell("", "github:viewer");

    expect(html).toContain("Status Board");
    expect(html).not.toContain("Audit Trail");
    expect(html).not.toContain('href="/audit"');
  });
});
