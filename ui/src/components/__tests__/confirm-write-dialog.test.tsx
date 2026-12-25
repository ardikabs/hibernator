import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

// Next.js uses automatic JSX runtime while Vitest's esbuild transform defaults to classic React.createElement.
(globalThis as unknown as { React: typeof React }).React = React;

import {
  ConfirmWriteDialog,
  shouldSurfaceWriteErrorOnPage,
} from "@/components/confirm-write-dialog";

describe("ConfirmWriteDialog", () => {
  it("renders title, description, structured review items, list section, and warnings", () => {
    const html = renderToStaticMarkup(
      <ConfirmWriteDialog
        title="Confirm bulk creation (2 exceptions)"
        description="Each target plan will receive its own ScheduleException."
        items={[
          { label: "Action", value: "Create 2 ScheduleExceptions" },
          { label: "Type", value: "awake" },
          { label: "Reason", value: "Release freeze" },
        ]}
        listSection={{
          heading: "Generated exceptions (2)",
          items: [
            { primary: "exception-20261225-ab12", secondary: "team-a/staging-api" },
            { primary: "exception-20261225-cd34", secondary: "team-b/staging-web" },
          ],
        }}
        warnings={["Selected plans use different timezones (Asia/Jakarta, UTC)."]}
        confirmLabel="Create 2 Exceptions"
        submitting={false}
        onConfirm={() => {}}
        onCancel={() => {}}
      />,
    );

    expect(html).toContain('class="action-dialog confirm-write-dialog"');
    expect(html).toContain("Confirm bulk creation (2 exceptions)");
    expect(html).toContain("Each target plan will receive its own ScheduleException.");
    expect(html).toContain("<dl");
    expect(html).toContain("Create 2 ScheduleExceptions");
    expect(html).toContain("Release freeze");
    expect(html).toContain("Generated exceptions (2)");
    expect(html).toContain("exception-20261225-ab12");
    expect(html).toContain("team-a/staging-api");
    expect(html).toContain("banner--warning");
    expect(html).toContain("Selected plans use different timezones");
    expect(html).toContain(">Create 2 Exceptions</button>");
    expect(html).not.toContain('role="alert"');
  });

  it("renders inline error alert and disables buttons while submitting", () => {
    const html = renderToStaticMarkup(
      <ConfirmWriteDialog
        title="Confirm HibernatePlan creation"
        items={[{ label: "Plan", value: "staging/app" }]}
        confirmLabel="Create HibernatePlan"
        busyLabel="Creating Plan..."
        submitting
        error="Webhook validation failed"
        onConfirm={() => {}}
        onCancel={() => {}}
      />,
    );

    expect(html).toContain('role="alert"');
    expect(html).toContain("Webhook validation failed");
    expect(html).toMatch(/<button[^>]*type="button"[^>]*disabled=""[^>]*>Cancel<\/button>/);
    expect(html).toMatch(/<button[^>]*type="submit"[^>]*disabled=""[^>]*>Creating Plan\.\.\.<\/button>/);
  });

  it("omits optional sections when empty or undefined", () => {
    const html = renderToStaticMarkup(
      <ConfirmWriteDialog
        title="Confirm update"
        items={[{ label: "Kind", value: "CloudProvider" }]}
        warnings={[]}
        confirmLabel="Save"
        submitting={false}
        onConfirm={() => {}}
        onCancel={() => {}}
      />,
    );

    expect(html).not.toContain("confirm-write-dialog__desc");
    expect(html).not.toContain("confirm-write-dialog__list-section");
    expect(html).not.toContain("banner--warning");
    expect(html).not.toContain("banner--error");
  });

  it("surfaces 400, 403, 409, and 422 errors on the page while keeping transient errors in the dialog", () => {
    expect(shouldSurfaceWriteErrorOnPage({ status: 400 })).toBe(true);
    expect(shouldSurfaceWriteErrorOnPage({ status: 403 })).toBe(true);
    expect(shouldSurfaceWriteErrorOnPage({ status: 409 })).toBe(true);
    expect(shouldSurfaceWriteErrorOnPage({ status: 422 })).toBe(true);

    expect(shouldSurfaceWriteErrorOnPage({ status: 429 })).toBe(false);
    expect(shouldSurfaceWriteErrorOnPage({ status: 500 })).toBe(false);
    expect(shouldSurfaceWriteErrorOnPage({ status: 502 })).toBe(false);
    expect(shouldSurfaceWriteErrorOnPage({ status: 503 })).toBe(false);
  });
});
