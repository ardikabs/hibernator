import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { FleetStreamEvent } from "@/lib/api/types";
import {
  createChunkedPaginationController,
  isReconnectFleetEvent,
  matchesFleetEventPrefixes,
  type ChunkFetchOutcome,
  type ChunkFetcher,
} from "@/lib/hooks/use-chunked-pagination";

interface FakeMeta {
  fleetTotal: number;
}

function makeRange(start: number, count: number): string[] {
  return Array.from({ length: count }, (_, i) => `item-${start + i}`);
}

async function flushMicrotasks() {
  await Promise.resolve();
  await Promise.resolve();
}

describe("createChunkedPaginationController", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("caches chunk 0 for pages 1..4 at 25/page and lazily fetches chunk 1 on page 5", async () => {
    const calls: Array<{ limit: number; offset: number }> = [];
    const fetcher: ChunkFetcher<string, FakeMeta> = async ({ limit, offset }) => {
      calls.push({ limit, offset });
      const total = 140;
      const count = Math.max(0, Math.min(limit, total - offset));
      return {
        ok: true,
        items: makeRange(offset + 1, count),
        pagination: { total, limit, offset, hasMore: offset + count < total },
        meta: { fleetTotal: total },
      };
    };

    const ctrl = createChunkedPaginationController<string, FakeMeta>({ coalesceMs: 100 });
    ctrl.setFilter("default", fetcher);
    await flushMicrotasks();

    expect(calls).toEqual([{ limit: 100, offset: 0 }]);
    expect(ctrl.getState().items).toEqual(makeRange(1, 25));
    expect(ctrl.getState().totalPages).toBe(6);
    expect(ctrl.getState().rangeStart).toBe(1);
    expect(ctrl.getState().rangeEnd).toBe(25);

    // Pages 2, 3, 4 slice locally from chunk 0 with zero extra API calls.
    ctrl.setPage(2);
    expect(ctrl.getState().items).toEqual(makeRange(26, 25));
    ctrl.setPage(3);
    expect(ctrl.getState().items).toEqual(makeRange(51, 25));
    ctrl.setPage(4);
    expect(ctrl.getState().items).toEqual(makeRange(76, 25));
    expect(calls).toHaveLength(1);

    // Navigating to page 5 crosses into chunk 1 and fetches offset=100.
    ctrl.setPage(5);
    expect(ctrl.getState().loadingChunk).toBe(true);
    // Previous rows stay visible while the new chunk loads.
    expect(ctrl.getState().items).toEqual(makeRange(76, 25));
    await flushMicrotasks();

    expect(calls).toEqual([
      { limit: 100, offset: 0 },
      { limit: 100, offset: 100 },
    ]);
    expect(ctrl.getState().loadingChunk).toBe(false);
    expect(ctrl.getState().items).toEqual(makeRange(101, 25));

    // Page 6 slices the remaining 15 items of chunk 1 locally.
    ctrl.setPage(6);
    expect(ctrl.getState().items).toEqual(makeRange(126, 15));
    expect(calls).toHaveLength(2);

    // Jumping back to page 1 or changing page size to 50/100 reuses cached chunk 0 (0 requests).
    ctrl.setPage(1);
    expect(ctrl.getState().items).toEqual(makeRange(1, 25));
    ctrl.setPageSize(50);
    expect(ctrl.getState().page).toBe(1);
    expect(ctrl.getState().items).toEqual(makeRange(1, 50));
    ctrl.setPageSize(100);
    expect(ctrl.getState().items).toEqual(makeRange(1, 100));
    expect(calls).toHaveLength(2);
  });

  it("resets to page 1 and clears cached chunks when filters change", async () => {
    const calls: Array<{ filter: string; offset: number }> = [];
    const makeFetcher = (filter: string, total: number): ChunkFetcher<string, FakeMeta> =>
      async ({ limit, offset }) => {
        calls.push({ filter, offset });
        const count = Math.max(0, Math.min(limit, total - offset));
        return {
          ok: true,
          items: makeRange(offset + 1, count).map((x) => `${filter}:${x}`),
          pagination: { total, limit, offset, hasMore: offset + count < total },
          meta: { fleetTotal: 200 },
        };
      };

    const ctrl = createChunkedPaginationController<string, FakeMeta>();
    ctrl.setFilter("a", makeFetcher("a", 150));
    await flushMicrotasks();
    ctrl.setPage(5);
    await flushMicrotasks();
    expect(ctrl.getState().page).toBe(5);

    ctrl.setFilter("b", makeFetcher("b", 10));
    await flushMicrotasks();
    expect(ctrl.getState().page).toBe(1);
    expect(ctrl.getState().pagination.total).toBe(10);
    expect(ctrl.getState().items).toHaveLength(10);
    expect(ctrl.getState().items[0]).toBe("b:item-1");
    expect(calls).toEqual([
      { filter: "a", offset: 0 },
      { filter: "a", offset: 100 },
      { filter: "b", offset: 0 },
    ]);
  });

  it("coalesces SSE refreshes, invalidates other chunks, and clamps page when total shrinks", async () => {
    let currentTotal = 150;
    const calls: number[] = [];
    const fetcher: ChunkFetcher<string, FakeMeta> = async ({ limit, offset }) => {
      calls.push(offset);
      const count = Math.max(0, Math.min(limit, currentTotal - offset));
      return {
        ok: true,
        items: makeRange(offset + 1, count),
        pagination: { total: currentTotal, limit, offset, hasMore: offset + count < currentTotal },
        meta: { fleetTotal: currentTotal },
      };
    };

    const ctrl = createChunkedPaginationController<string, FakeMeta>({ coalesceMs: 200 });
    ctrl.setFilter("all", fetcher);
    await flushMicrotasks();
    ctrl.setPage(5); // loads chunk 1
    await flushMicrotasks();
    expect(calls).toEqual([0, 100]);

    // Burst of 3 SSE events while total shrinks from 150 down to 40 (max page 2, chunk 0).
    currentTotal = 40;
    ctrl.scheduleRefresh();
    vi.advanceTimersByTime(100);
    ctrl.scheduleRefresh();
    vi.advanceTimersByTime(100);
    ctrl.scheduleRefresh();
    expect(calls).toEqual([0, 100]);

    vi.advanceTimersByTime(200);
    // Refreshes active chunk (100), sees total=40 so clamps page to 2 (chunk 0 was invalidated),
    // then immediately fetches chunk 0!
    await flushMicrotasks();
    await flushMicrotasks();

    expect(calls).toEqual([0, 100, 100, 0]);
    expect(ctrl.getState().page).toBe(2);
    expect(ctrl.getState().totalPages).toBe(2);
    expect(ctrl.getState().items).toEqual(makeRange(26, 15));
    expect(ctrl.getState().refreshing).toBe(false);
    expect(ctrl.getState().loadingChunk).toBe(false);
  });

  it("aborts superseded chunk fetches and ignores stale responses", async () => {
    const resolvers: Array<{
      signal: AbortSignal;
      resolve: (outcome: ChunkFetchOutcome<string, FakeMeta>) => void;
    }> = [];

    const fetcher: ChunkFetcher<string, FakeMeta> = ({ signal }) =>
      new Promise((resolve) => {
        resolvers.push({ signal, resolve });
      });

    const ctrl = createChunkedPaginationController<string, FakeMeta>();
    ctrl.setFilter("f1", fetcher);
    expect(resolvers).toHaveLength(1);

    ctrl.setFilter("f2", fetcher);
    expect(resolvers).toHaveLength(2);
    expect(resolvers[0].signal.aborted).toBe(true);
    expect(resolvers[1].signal.aborted).toBe(false);

    // Resolving the aborted f1 request must not overwrite state.
    resolvers[0].resolve({
      ok: true,
      items: ["stale"],
      pagination: { total: 1, limit: 100, offset: 0, hasMore: false },
      meta: { fleetTotal: 1 },
    });
    await flushMicrotasks();
    expect(ctrl.getState().loaded).toBe(false);

    resolvers[1].resolve({
      ok: true,
      items: ["fresh"],
      pagination: { total: 1, limit: 100, offset: 0, hasMore: false },
      meta: { fleetTotal: 1 },
    });
    await flushMicrotasks();
    expect(ctrl.getState().loaded).toBe(true);
    expect(ctrl.getState().items).toEqual(["fresh"]);
  });

  it("surfaces API and network errors and recovers on manual refresh", async () => {
    let attempt = 0;
    const fetcher: ChunkFetcher<string, FakeMeta> = async () => {
      attempt += 1;
      if (attempt === 1) {
        return { ok: false, error: { status: 403, code: "forbidden", message: "denied" } };
      }
      if (attempt === 2) {
        throw new Error("offline");
      }
      return {
        ok: true,
        items: ["ok-1"],
        pagination: { total: 1, limit: 100, offset: 0, hasMore: false },
        meta: { fleetTotal: 1 },
      };
    };

    const ctrl = createChunkedPaginationController<string, FakeMeta>({
      networkErrorMessage: "network down",
    });
    ctrl.setFilter("all", fetcher);
    await flushMicrotasks();
    expect(ctrl.getState().error).toEqual({ status: 403, code: "forbidden", message: "denied" });

    ctrl.refresh();
    await flushMicrotasks();
    expect(ctrl.getState().error).toEqual({ status: 0, code: "network_error", message: "network down" });

    ctrl.refresh();
    await flushMicrotasks();
    expect(ctrl.getState().error).toBeNull();
    expect(ctrl.getState().items).toEqual(["ok-1"]);
  });
});

describe("SSE fleet event prefix matching", () => {
  it("matches reconnect reload events regardless of prefix filter", () => {
    const reloadEvent: FleetStreamEvent = {
      type: "plan.updated",
      timestamp: "2026-12-01T00:00:00Z",
    };
    expect(isReconnectFleetEvent(reloadEvent)).toBe(true);
    expect(matchesFleetEventPrefixes(reloadEvent, ["exception."])).toBe(true);
    expect(matchesFleetEventPrefixes(reloadEvent, ["connector."])).toBe(true);
  });

  it("filters resource-scoped events strictly by prefix", () => {
    const connEvent: FleetStreamEvent = {
      type: "connector.updated",
      resourceKind: "CloudProvider",
      namespace: "team-a",
      name: "aws-prod",
      timestamp: "2026-12-01T00:00:00Z",
    };
    expect(isReconnectFleetEvent(connEvent)).toBe(false);
    expect(matchesFleetEventPrefixes(connEvent, ["exception."])).toBe(false);
    expect(matchesFleetEventPrefixes(connEvent, ["plan.", "exception."])).toBe(false);
    expect(matchesFleetEventPrefixes(connEvent, ["connector.", "plan."])).toBe(true);
    expect(matchesFleetEventPrefixes(null, ["plan."])).toBe(false);
  });
});
