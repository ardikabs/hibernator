import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

import { ActivityBell } from "@/components/activity-bell";
import { ActivityContext, type ActivityContextValue } from "@/components/activity-context";
import { FleetEventsContext, type FleetEventsContextValue } from "@/components/fleet-events-context";
import type { ActivityEvent } from "@/lib/api/types";

function makeEvent(overrides: Partial<ActivityEvent> = {}): ActivityEvent {
  return {
    id: "evt-1",
    timestamp: "2026-12-31T02:00:00.000Z",
    category: "plan",
    kind: "plan.failed",
    severity: "error",
    resourceKind: "HibernatePlan",
    namespace: "staging",
    name: "web-app",
    title: "web-app entered Error",
    detail: "RDS stop timed out",
    actor: "github:alice",
    ...overrides,
  };
}

function renderBell(
  activity: Partial<ActivityContextValue>,
  options: {
    initialOpen?: boolean;
    initialFilters?: { category: "all" | "plan" | "exception" | "connector"; alertsOnly: boolean };
    streamStatus?: FleetEventsContextValue["status"];
  } = {},
): string {
  const ctx: ActivityContextValue = {
    items: [],
    loading: false,
    error: null,
    retentionCapacity: 200,
    unreadCount: 0,
    highestUnreadSeverity: null,
    isUnread: () => false,
    markRead: () => {},
    markAllRead: () => {},
    retry: () => {},
    toasts: [],
    dismissToast: () => {},
    ...activity,
  };

  const fleet: FleetEventsContextValue = {
    status: options.streamStatus ?? "connected",
    revision: 0,
    sync: null,
    controllerVersion: null,
    lastEvent: null,
    subscribeActivity: () => () => {},
  };

  return renderToStaticMarkup(
    <FleetEventsContext.Provider value={fleet}>
      <ActivityContext.Provider value={ctx}>
        <ActivityBell
          initialOpen={options.initialOpen}
          initialFilters={options.initialFilters}
        />
      </ActivityContext.Provider>
    </FleetEventsContext.Provider>,
  );
}

describe("ActivityBell", () => {
  it("renders closed bell trigger with no badge when unreadCount is 0", () => {
    const html = renderBell({ unreadCount: 0 });
    expect(html).toContain('aria-label="Activity notifications"');
    expect(html).toContain('aria-expanded="false"');
    expect(html).toContain('aria-haspopup="dialog"');
    expect(html).not.toContain("activity-bell__badge");
    expect(html).not.toContain("activity-popover");
  });

  it("renders severity-colored unread badges and caps at 99+", () => {
    const errHtml = renderBell({ unreadCount: 3, highestUnreadSeverity: "error" });
    expect(errHtml).toContain('aria-label="Activity notifications, 3 unread"');
    expect(errHtml).toContain("activity-bell__badge--error");
    expect(errHtml).toContain(">3<");

    const warnHtml = renderBell({ unreadCount: 12, highestUnreadSeverity: "warning" });
    expect(warnHtml).toContain("activity-bell__badge--warning");
    expect(warnHtml).toContain(">12<");

    const capHtml = renderBell({ unreadCount: 140, highestUnreadSeverity: "info" });
    expect(capHtml).toContain("activity-bell__badge--info");
    expect(capHtml).toContain(">99+<");
  });

  it("renders feed items with valid hrefs, actor attribution, and non-link deleted rows", () => {
    const planEv = makeEvent({ id: "e-plan" });
    const excEv = makeEvent({
      id: "e-exc",
      category: "exception",
      kind: "exception.state_changed",
      severity: "warning",
      resourceKind: "ScheduleException",
      namespace: "staging",
      name: "release-freeze",
      title: "Exception release-freeze is Detached",
      detail: "Target plan web-app no longer exists",
      actor: undefined,
    });
    const deletedEv = makeEvent({
      id: "e-del",
      category: "connector",
      kind: "connector.deleted",
      severity: "info",
      resourceKind: "K8SCluster",
      namespace: "infra",
      name: "old-eks",
      title: "K8SCluster old-eks deleted",
      detail: undefined,
      actor: "github:bob",
    });

    const html = renderBell(
      {
        items: [planEv, excEv, deletedEv],
        unreadCount: 1,
        highestUnreadSeverity: "error",
        isUnread: (ev) => ev.id === "e-plan",
        retentionCapacity: 200,
      },
      { initialOpen: true },
    );

    expect(html).toContain('role="dialog"');
    expect(html).toContain('role="group"');
    expect(html).toContain('aria-label="Filter by category"');
    expect(html).toContain('aria-pressed="true"');
    expect(html).not.toContain('role="tablist"');
    expect(html).toContain("Recent activity");
    expect(html).toContain("Mark all read");
    expect(html).toContain('href="/plans/staging/web-app"');
    expect(html).toContain('href="/exceptions?namespace=staging&amp;search=release-freeze"');
    expect(html).toContain("by github:alice");
    expect(html).toContain("by github:bob");
    expect(html).toContain("activity-row__static");
    expect(html).toContain("Deleted");
    expect(html).not.toContain("/connectors/K8SCluster/infra/old-eks");
    expect(html).toContain("Retention: last 200 fleet events");
  });

  it("renders unread deleted rows as clickable mark-read buttons without dead hrefs", () => {
    const unreadDeleted = makeEvent({
      id: "e-del-unread",
      category: "plan",
      kind: "plan.deleted",
      severity: "info",
      resourceKind: "HibernatePlan",
      namespace: "staging",
      name: "gone-plan",
      title: "Plan gone-plan deleted",
    });

    const html = renderBell(
      {
        items: [unreadDeleted],
        unreadCount: 1,
        highestUnreadSeverity: "info",
        isUnread: () => true,
      },
      { initialOpen: true },
    );

    expect(html).toContain('class="activity-row__static activity-row__static--action"');
    expect(html).toContain('aria-label="Mark read: Plan gone-plan deleted"');
    expect(html).not.toContain("/plans/staging/gone-plan");
  });

  it("renders honest loading, empty, filtered-empty, error, inline catch-up error, and stream offline states", () => {
    const loadingHtml = renderBell({ loading: true }, { initialOpen: true });
    expect(loadingHtml).toContain("Loading recent activity...");

    const errorHtml = renderBell(
      { error: { status: 503, code: "service_unavailable", message: "Backend unavailable." } },
      { initialOpen: true },
    );
    expect(errorHtml).toContain("Could not load recent activity.");
    expect(errorHtml).toContain("Retry");

    const inlineErrorHtml = renderBell(
      {
        items: [makeEvent()],
        error: { status: 502, code: "bad_gateway", message: "Upstream unreachable." },
      },
      { initialOpen: true },
    );
    expect(inlineErrorHtml).toContain("Could not refresh recent activity.");
    expect(inlineErrorHtml).toContain("web-app entered Error");

    const emptyHtml = renderBell({ items: [] }, { initialOpen: true });
    expect(emptyHtml).toContain("No recent activity yet.");

    const filteredEmptyHtml = renderBell(
      { items: [makeEvent({ category: "plan", severity: "info" })] },
      { initialOpen: true, initialFilters: { category: "connector", alertsOnly: false } },
    );
    expect(filteredEmptyHtml).toContain("No activity matches these filters.");
    expect(filteredEmptyHtml).toContain("Reset filters");

    const offlineHtml = renderBell({ items: [] }, { initialOpen: true, streamStatus: "error" });
    expect(offlineHtml).toContain("Offline: live updates paused");
  });
});
