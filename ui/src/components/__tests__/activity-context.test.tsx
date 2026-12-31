import React, { StrictMode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import type { ActivityEvent, ActivityQueryParams, ActivityResponse } from "@/lib/api/types";
import {
  ActivityProvider,
  createActivityController,
  isReconnectReloadEvent,
  useActivity,
  type ActivityFetchOutcome,
  type ActivityFetcher,
} from "@/components/activity-context";
import { FleetEventsContext, type FleetEventsContextValue } from "@/components/fleet-events-context";
import { createReloadEvent } from "@/lib/hooks/reconnect-tracker";
import {
  countUnread,
  isActivityUnread,
  watermarkStorageKey,
  type StorageLike,
} from "@/lib/views/activity";

(globalThis as unknown as { React: typeof React }).React = React;

function makeEvent(overrides: Partial<ActivityEvent> = {}): ActivityEvent {
  return {
    id: "evt-1",
    timestamp: "2026-12-31T02:00:00.000Z",
    category: "plan",
    kind: "plan.phase_changed",
    severity: "info",
    resourceKind: "HibernatePlan",
    namespace: "staging",
    name: "web-app",
    title: "web-app is now Hibernated",
    ...overrides,
  };
}

function memoryStorage(): StorageLike & { map: Map<string, string> } {
  const map = new Map<string, string>();
  return {
    map,
    getItem: (key) => map.get(key) ?? null,
    setItem: (key, value) => {
      map.set(key, value);
    },
  };
}

function okResponse(items: ActivityEvent[], generatedAt = "2026-12-31T03:00:00.000Z"): ActivityResponse {
  return {
    generatedAt,
    items,
    hasMore: false,
    retentionCapacity: 200,
  };
}

describe("createActivityController", () => {
  it("initializes watermark on first visit to generatedAt for zero initial unread while keeping items visible", async () => {
    const storage = memoryStorage();
    const initial = [
      makeEvent({ id: "e1", timestamp: "2026-12-31T02:55:00.000Z", severity: "error" }),
      makeEvent({ id: "e2", timestamp: "2026-12-31T02:50:00.000Z", severity: "info" }),
    ];
    const fetcher = vi.fn<ActivityFetcher>(async () => ({
      ok: true,
      data: okResponse(initial, "2026-12-31T03:00:00.000Z"),
    }));

    const controller = createActivityController({
      subject: "github:alice",
      fetcher,
      storage,
      now: () => "2026-12-31T03:00:00.000Z",
    });

    await controller.init();
    const state = controller.getState();

    expect(fetcher).toHaveBeenCalledWith({ limit: 100 }, expect.any(AbortSignal));
    expect(state.loading).toBe(false);
    expect(state.items).toHaveLength(2);
    expect(state.watermark?.lastReadAt).toBe("2026-12-31T03:00:00.000Z");
    expect(countUnread(state.items, state.watermark)).toBe(0);
    // Initial load never spawns toasts even for error items.
    expect(state.toasts).toHaveLength(0);
  });

  it("preserves stored watermark on returning visits and counts newer events as unread", async () => {
    const storage = memoryStorage();
    storage.setItem(
      watermarkStorageKey("github:alice"),
      JSON.stringify({ lastReadAt: "2026-12-31T02:00:00.000Z", readIds: [] }),
    );
    const initial = [
      makeEvent({ id: "e-new", timestamp: "2026-12-31T02:30:00.000Z", severity: "warning" }),
      makeEvent({ id: "e-old", timestamp: "2026-12-31T01:30:00.000Z", severity: "info" }),
    ];
    const controller = createActivityController({
      subject: "github:alice",
      fetcher: async () => ({ ok: true, data: okResponse(initial, "2026-12-31T03:00:00.000Z") }),
      storage,
    });

    await controller.init();
    const state = controller.getState();
    expect(countUnread(state.items, state.watermark)).toBe(1);
    expect(state.toasts).toHaveLength(0);
  });

  it("handles live SSE events, spawns toasts only for error/warning, and caps toast stack at 3", async () => {
    const storage = memoryStorage();
    const controller = createActivityController({
      subject: "github:alice",
      fetcher: async () => ({ ok: true, data: okResponse([], "2026-12-31T03:00:00.000Z") }),
      storage,
      now: () => "2026-12-31T03:00:00.000Z",
    });
    await controller.init();

    controller.handleLiveEvent(makeEvent({ id: "i1", severity: "info", timestamp: "2026-12-31T03:01:00.000Z" }));
    controller.handleLiveEvent(makeEvent({ id: "s1", severity: "success", timestamp: "2026-12-31T03:02:00.000Z" }));
    expect(controller.getState().toasts).toHaveLength(0);
    expect(countUnread(controller.getState().items, controller.getState().watermark)).toBe(2);

    controller.handleLiveEvent(makeEvent({ id: "w1", severity: "warning", timestamp: "2026-12-31T03:03:00.000Z" }));
    controller.handleLiveEvent(makeEvent({ id: "e1", severity: "error", timestamp: "2026-12-31T03:04:00.000Z" }));
    controller.handleLiveEvent(makeEvent({ id: "w2", severity: "warning", timestamp: "2026-12-31T03:05:00.000Z" }));
    controller.handleLiveEvent(makeEvent({ id: "e2", severity: "error", timestamp: "2026-12-31T03:06:00.000Z" }));

    expect(controller.getState().toasts.map((t) => t.id)).toEqual(["e2", "w2", "e1"]);
    controller.dismissToast("w2");
    expect(controller.getState().toasts.map((t) => t.id)).toEqual(["e2", "e1"]);
  });

  it("fetches missed events on reconnect with since param and merges without spawning toasts", async () => {
    const storage = memoryStorage();
    const calls: ActivityQueryParams[] = [];
    let callIdx = 0;
    const fetcher: ActivityFetcher = async (params) => {
      calls.push(params);
      callIdx += 1;
      if (callIdx === 1) {
        return {
          ok: true,
          data: okResponse(
            [makeEvent({ id: "e1", timestamp: "2026-12-31T02:50:00.000Z" })],
            "2026-12-31T03:00:00.000Z",
          ),
        };
      }
      return {
        ok: true,
        data: okResponse(
          [
            makeEvent({
              id: "e-missed",
              severity: "error",
              timestamp: "2026-12-31T03:05:00.000Z",
              title: "plan failed during disconnect",
            }),
          ],
          "2026-12-31T03:06:00.000Z",
        ),
      };
    };

    const controller = createActivityController({
      subject: "github:alice",
      fetcher,
      storage,
    });
    await controller.init();
    await controller.handleReconnect();

    expect(calls).toEqual([
      { limit: 100 },
      { since: "2026-12-31T02:49:59.000Z", limit: 100 },
    ]);
    expect(controller.getState().items.map((e) => e.id)).toEqual(["e-missed", "e1"]);
    expect(countUnread(controller.getState().items, controller.getState().watermark)).toBe(1);
    expect(controller.getState().toasts).toHaveLength(0);
  });

  it("surfaces catch-up errors without losing loaded items and clears error on successful reconnect or retry", async () => {
    const storage = memoryStorage();
    let attempt = 0;
    const fetcher: ActivityFetcher = async () => {
      attempt += 1;
      if (attempt === 1) {
        return {
          ok: true,
          data: okResponse(
            [makeEvent({ id: "e1", timestamp: "2026-12-31T02:50:00.000Z" })],
            "2026-12-31T03:00:00.000Z",
          ),
        };
      }
      if (attempt === 2) {
        return {
          ok: false,
          error: { status: 502, code: "bad_gateway", message: "Upstream temporarily unreachable." },
        };
      }
      if (attempt === 3) {
        throw new Error("socket hang up");
      }
      return {
        ok: true,
        data: okResponse(
          [makeEvent({ id: "e2", timestamp: "2026-12-31T03:05:00.000Z" })],
          "2026-12-31T03:06:00.000Z",
        ),
      };
    };

    const controller = createActivityController({
      subject: "github:alice",
      fetcher,
      storage,
    });
    await controller.init();
    expect(controller.getState().items.map((e) => e.id)).toEqual(["e1"]);

    // HTTP failure on catch-up sets error while keeping items intact.
    await controller.handleReconnect();
    expect(controller.getState().error?.status).toBe(502);
    expect(controller.getState().items.map((e) => e.id)).toEqual(["e1"]);

    // Thrown network error on catch-up also sets error while keeping items intact.
    await controller.handleReconnect();
    expect(controller.getState().error?.code).toBe("network_error");
    expect(controller.getState().items.map((e) => e.id)).toEqual(["e1"]);

    // Successful reconnect clears error and merges new items.
    await controller.handleReconnect();
    expect(controller.getState().error).toBeNull();
    expect(controller.getState().items.map((e) => e.id)).toEqual(["e2", "e1"]);
  });

  it("syncs watermark updates across tabs via storage events for the same subject only", async () => {
    const storage = memoryStorage();
    const ev = makeEvent({ id: "e1", timestamp: "2026-12-31T03:05:00.000Z" });
    const controller = createActivityController({
      subject: "github:alice",
      fetcher: async () => ({ ok: true, data: okResponse([], "2026-12-31T03:00:00.000Z") }),
      storage,
    });
    await controller.init();
    controller.handleLiveEvent(ev);
    expect(countUnread(controller.getState().items, controller.getState().watermark)).toBe(1);

    // Other user's key is ignored.
    controller.handleStorageEvent(
      watermarkStorageKey("github:bob"),
      JSON.stringify({ lastReadAt: "2026-12-31T04:00:00.000Z", readIds: [] }),
    );
    expect(countUnread(controller.getState().items, controller.getState().watermark)).toBe(1);

    // Same user's key clears unread immediately.
    controller.handleStorageEvent(
      watermarkStorageKey("github:alice"),
      JSON.stringify({ lastReadAt: "2026-12-31T04:00:00.000Z", readIds: [] }),
    );
    expect(countUnread(controller.getState().items, controller.getState().watermark)).toBe(0);

    // removeItem (newValue === null) refreshes watermark from storage cleanly.
    storage.map.delete(watermarkStorageKey("github:alice"));
    controller.handleStorageEvent(watermarkStorageKey("github:alice"), null);
    expect(controller.getState().watermark).toBeNull();

    // localStorage.clear() (key === null) also refreshes watermark from storage cleanly.
    storage.setItem(
      watermarkStorageKey("github:alice"),
      JSON.stringify({ lastReadAt: "2026-12-31T04:00:00.000Z", readIds: [] }),
    );
    controller.handleStorageEvent(
      watermarkStorageKey("github:alice"),
      JSON.stringify({ lastReadAt: "2026-12-31T04:00:00.000Z", readIds: [] }),
    );
    expect(controller.getState().watermark).not.toBeNull();
    storage.map.clear();
    controller.handleStorageEvent(null, null);
    expect(controller.getState().watermark).toBeNull();
  });

  it("survives React StrictMode init -> dispose -> init remount without dropping subscribers or latching disposed", async () => {
    const storage = memoryStorage();
    const resolvers: Array<{
      signal: AbortSignal;
      resolve: (outcome: ActivityFetchOutcome) => void;
    }> = [];

    const fetcher: ActivityFetcher = (_params, signal) =>
      new Promise<ActivityFetchOutcome>((resolve) => {
        resolvers.push({ signal, resolve });
      });

    const controller = createActivityController({
      subject: "github:alice",
      fetcher,
      storage,
    });

    // Simulate useSyncExternalStore subscribing before effect mount.
    const listener = vi.fn();
    const unsubscribe = controller.subscribe(listener);

    // First mount -> StrictMode simulated unmount -> StrictMode remount.
    const firstInit = controller.init();
    expect(resolvers).toHaveLength(1);
    expect(resolvers[0].signal.aborted).toBe(false);

    controller.dispose();
    expect(resolvers[0].signal.aborted).toBe(true);

    const secondInit = controller.init();
    expect(resolvers).toHaveLength(2);
    expect(resolvers[1].signal.aborted).toBe(false);

    // First (aborted) fetch resolves late: must be ignored.
    resolvers[0].resolve({
      ok: true,
      data: okResponse([makeEvent({ id: "stale" })], "2026-12-31T02:00:00.000Z"),
    });
    await firstInit;
    expect(controller.getState().items).toHaveLength(0);

    // Second fetch completes: must update state and notify the original subscriber.
    const callsBeforeResolve = listener.mock.calls.length;
    resolvers[1].resolve({
      ok: true,
      data: okResponse([makeEvent({ id: "fresh" })], "2026-12-31T03:00:00.000Z"),
    });
    await secondInit;

    expect(controller.getState().loading).toBe(false);
    expect(controller.getState().items.map((e) => e.id)).toEqual(["fresh"]);
    expect(listener.mock.calls.length).toBeGreaterThan(callsBeforeResolve);

    // Subsequent dispose -> init when already loaded re-activates without refetching.
    controller.dispose();
    await controller.init();
    expect(resolvers).toHaveLength(2);
    controller.handleLiveEvent(makeEvent({ id: "live-after-remount", timestamp: "2026-12-31T03:01:00.000Z" }));
    expect(controller.getState().items.map((e) => e.id)).toEqual(["live-after-remount", "fresh"]);

    unsubscribe();
  });

  it("renders ActivityProvider cleanly inside React.StrictMode", () => {
    const fleet: FleetEventsContextValue = {
      status: "connected",
      revision: 0,
      sync: null,
      controllerVersion: null,
      lastEvent: null,
      subscribeActivity: () => () => {},
    };
    function Probe() {
      const { loading, unreadCount } = useActivity();
      return <span data-loading={String(loading)} data-unread={String(unreadCount)} />;
    }

    const html = renderToStaticMarkup(
      <StrictMode>
        <FleetEventsContext.Provider value={fleet}>
          <ActivityProvider subject="github:alice">
            <Probe />
          </ActivityProvider>
        </FleetEventsContext.Provider>
      </StrictMode>,
    );
    expect(html).toContain('data-loading="true"');
    expect(html).toContain('data-unread="0"');
  });

  it("preserves early live SSE events as unread on first visit and applies buffered markRead without leaking browser clock", async () => {
    const storage = memoryStorage();
    let resolveInitial!: (outcome: ActivityFetchOutcome) => void;
    const fetcher: ActivityFetcher = () =>
      new Promise<ActivityFetchOutcome>((resolve) => {
        resolveInitial = resolve;
      });

    const controller = createActivityController({
      subject: "github:alice",
      fetcher,
      storage,
      // Skewed browser clock +10m ahead — must never be written to lastReadAt.
      now: () => "2026-12-31T03:10:00.000Z",
    });

    const initPromise = controller.init();

    // Two live SSE events arrive before loadInitial resolves.
    const ev1 = makeEvent({
      id: "live-1",
      severity: "error",
      timestamp: "2026-12-31T03:00:00.000Z",
    });
    const ev2 = makeEvent({
      id: "live-2",
      severity: "warning",
      timestamp: "2026-12-31T03:00:01.000Z",
    });
    controller.handleLiveEvent(ev1);
    controller.handleLiveEvent(ev2);

    // User clicks View on ev1's toast before loadInitial finishes.
    controller.markRead(ev1);
    expect(storage.map.size).toBe(0);

    // Historical feed resolves with generatedAt after the early live events.
    const hist1 = makeEvent({ id: "hist-1", timestamp: "2026-12-31T02:50:00.000Z" });
    const hist2 = makeEvent({ id: "hist-2", timestamp: "2026-12-31T02:55:00.000Z" });
    resolveInitial({
      ok: true,
      data: okResponse([hist2, hist1], "2026-12-31T03:00:02.000Z"),
    });
    await initPromise;

    const state = controller.getState();
    expect(state.watermark?.lastReadAt).toBe("2026-12-31T02:59:59.999Z");
    expect(state.watermark?.readIds).toEqual(["live-1"]);
    expect(isActivityUnread(hist1, state.watermark)).toBe(false);
    expect(isActivityUnread(hist2, state.watermark)).toBe(false);
    expect(isActivityUnread(ev1, state.watermark)).toBe(false);
    expect(isActivityUnread(ev2, state.watermark)).toBe(true);
    expect(countUnread(state.items, state.watermark)).toBe(1);
  });

  it("uses server timestamps on markAllRead even when browser clock is ahead (+5m) or behind (-5m)", async () => {
    const storageAhead = memoryStorage();
    const controllerAhead = createActivityController({
      subject: "github:alice",
      fetcher: async () => ({
        ok: true,
        data: okResponse(
          [makeEvent({ id: "e1", timestamp: "2026-12-31T02:58:00.000Z" })],
          "2026-12-31T03:00:00.000Z",
        ),
      }),
      storage: storageAhead,
      now: () => "2026-12-31T03:05:00.000Z",
    });
    await controllerAhead.init();
    controllerAhead.markAllRead();
    expect(controllerAhead.getState().watermark?.lastReadAt).toBe("2026-12-31T03:00:00.000Z");
    controllerAhead.handleLiveEvent(
      makeEvent({ id: "e-next", timestamp: "2026-12-31T03:01:00.000Z" }),
    );
    expect(countUnread(controllerAhead.getState().items, controllerAhead.getState().watermark)).toBe(1);

    const storageBehind = memoryStorage();
    const controllerBehind = createActivityController({
      subject: "github:bob",
      fetcher: async () => ({
        ok: true,
        data: okResponse([], "2026-12-31T03:00:00.000Z"),
      }),
      storage: storageBehind,
      now: () => "2026-12-31T02:55:00.000Z",
    });
    await controllerBehind.init();
    controllerBehind.handleLiveEvent(
      makeEvent({ id: "e-live", timestamp: "2026-12-31T03:02:00.000Z" }),
    );
    controllerBehind.markAllRead();
    expect(controllerBehind.getState().watermark?.lastReadAt).toBe("2026-12-31T03:02:00.000Z");
    expect(countUnread(controllerBehind.getState().items, controllerBehind.getState().watermark)).toBe(0);
  });

  it("surfaces errors and recovers on retry", async () => {
    const storage = memoryStorage();
    let attempt = 0;
    const controller = createActivityController({
      subject: "github:alice",
      fetcher: async () => {
        attempt += 1;
        if (attempt === 1) {
          return { ok: false, error: { status: 503, code: "service_unavailable", message: "Activity store unavailable." } };
        }
        return { ok: true, data: okResponse([makeEvent()], "2026-12-31T03:00:00.000Z") };
      },
      storage,
    });

    await controller.init();
    expect(controller.getState().error?.status).toBe(503);

    await controller.retry();
    expect(controller.getState().error).toBeNull();
    expect(controller.getState().items).toHaveLength(1);
  });
});

describe("isReconnectReloadEvent", () => {
  it("matches reconnect reload events and ignores resource-scoped updates", () => {
    expect(isReconnectReloadEvent(createReloadEvent())).toBe(true);
    expect(
      isReconnectReloadEvent({
        type: "plan.updated",
        resourceKind: "HibernatePlan",
        namespace: "prod",
        name: "api",
        timestamp: "2026-12-31T03:00:00.000Z",
      }),
    ).toBe(false);
    expect(isReconnectReloadEvent(null)).toBe(false);
  });
});
