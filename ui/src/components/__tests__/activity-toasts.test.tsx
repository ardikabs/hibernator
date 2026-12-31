import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

import { ActivityContext, type ActivityContextValue } from "@/components/activity-context";
import { ActivityToasts, createPausableTimer } from "@/components/activity-toasts";
import type { ActivityEvent } from "@/lib/api/types";
import { ACTIVITY_WARNING_TOAST_MS } from "@/lib/views/activity";

function makeToast(overrides: Partial<ActivityEvent> = {}): ActivityEvent {
  return {
    id: "toast-1",
    timestamp: "2026-12-31T03:00:00.000Z",
    category: "plan",
    kind: "plan.failed",
    severity: "error",
    resourceKind: "HibernatePlan",
    namespace: "prod",
    name: "payments",
    title: "payments entered Error",
    detail: "EKS scale-down timed out",
    ...overrides,
  };
}

function renderToasts(toasts: ActivityEvent[]): string {
  const ctx: ActivityContextValue = {
    items: toasts,
    loading: false,
    error: null,
    retentionCapacity: 200,
    unreadCount: toasts.length,
    highestUnreadSeverity: toasts[0]?.severity ?? null,
    isUnread: () => true,
    markRead: () => {},
    markAllRead: () => {},
    retry: () => {},
    toasts,
    dismissToast: () => {},
  };

  return renderToStaticMarkup(
    <ActivityContext.Provider value={ctx}>
      <ActivityToasts />
    </ActivityContext.Provider>,
  );
}

describe("ActivityToasts", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("keeps the live region container persistently mounted when there are no active toasts", () => {
    const html = renderToasts([]);
    expect(html).toContain('class="activity-toasts"');
    expect(html).toContain('role="region"');
    expect(html).toContain('aria-label="Critical activity alerts"');
    expect(html).toContain('aria-live="polite"');
    expect(html).not.toContain('class="activity-toast ');
  });

  it("renders error as role=alert and warning as role=status with View links for active resources", () => {
    const html = renderToasts([
      makeToast({ id: "t-err", severity: "error" }),
      makeToast({
        id: "t-warn",
        severity: "warning",
        category: "connector",
        kind: "connector.degraded",
        resourceKind: "CloudProvider",
        namespace: "infra",
        name: "aws-prod",
        title: "CloudProvider aws-prod is Not Ready",
      }),
    ]);

    expect(html).toContain('role="region"');
    expect(html).toContain('aria-label="Critical activity alerts"');
    expect(html).toContain('role="alert"');
    expect(html).toContain('role="status"');
    expect(html).toContain('href="/plans/prod/payments"');
    expect(html).toContain('href="/connectors/CloudProvider/infra/aws-prod"');
    expect(html).toContain("Dismiss");
  });

  it("omits View link when the toast resource was deleted", () => {
    const html = renderToasts([
      makeToast({
        id: "t-del",
        severity: "warning",
        kind: "plan.deleted",
        title: "Plan payments deleted",
      }),
    ]);

    expect(html).not.toContain('href="/plans/prod/payments"');
    expect(html).toContain("Dismiss");
  });

  it("auto-dismisses warning timer after 10s and pauses cleanly on hover/focus", () => {
    vi.useFakeTimers();
    let nowMs = 1_000;
    const onComplete = vi.fn();

    const timer = createPausableTimer(onComplete, ACTIVITY_WARNING_TOAST_MS, () => nowMs);

    // Advance 4s, then pause.
    nowMs += 4_000;
    vi.advanceTimersByTime(4_000);
    timer.pause();
    expect(onComplete).not.toHaveBeenCalled();

    // Wait 20s while paused: must not fire.
    nowMs += 20_000;
    vi.advanceTimersByTime(20_000);
    expect(onComplete).not.toHaveBeenCalled();

    // Resume: 6s remain.
    timer.resume();
    nowMs += 5_999;
    vi.advanceTimersByTime(5_999);
    expect(onComplete).not.toHaveBeenCalled();

    nowMs += 1;
    vi.advanceTimersByTime(1);
    expect(onComplete).toHaveBeenCalledTimes(1);

    // Calling resume() after completion must never double-fire onComplete.
    timer.resume();
    vi.advanceTimersByTime(ACTIVITY_WARNING_TOAST_MS);
    expect(onComplete).toHaveBeenCalledTimes(1);
  });
});
