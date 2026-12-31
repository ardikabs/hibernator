import { describe, expect, it } from "vitest";
import type { ActivityEvent } from "@/lib/api/types";
import {
  ACTIVITY_MAX_READ_IDS,
  DEFAULT_ACTIVITY_FILTERS,
  activityHref,
  countUnread,
  enqueueToast,
  filterActivityEvents,
  formatRelativeTime,
  formatUnreadBadge,
  hasActiveActivityFilters,
  highestUnreadSeverity,
  isActivityUnread,
  isDeletedActivity,
  latestActivityTimestamp,
  markAllReadInWatermark,
  markEventReadInWatermark,
  mergeActivityEvents,
  parseWatermark,
  readWatermark,
  shouldSpawnToast,
  unreadBadgeTone,
  watermarkStorageKey,
  writeWatermark,
  type StorageLike,
} from "@/lib/views/activity";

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
    title: "web-app started Hibernating",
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

describe("activity watermark persistence", () => {
  it("scopes keys per user subject and round-trips safely", () => {
    const storage = memoryStorage();
    const aliceWm = { lastReadAt: "2026-12-31T01:00:00.000Z", readIds: ["a1", "a2"] };
    const bobWm = { lastReadAt: "2026-12-31T02:00:00.000Z", readIds: ["b1"] };

    expect(writeWatermark("github:alice", aliceWm, storage)).toBe(true);
    expect(writeWatermark("github:bob", bobWm, storage)).toBe(true);

    expect(storage.map.has(watermarkStorageKey("github:alice"))).toBe(true);
    expect(readWatermark("github:alice", storage)).toEqual(aliceWm);
    expect(readWatermark("github:bob", storage)).toEqual(bobWm);
    expect(readWatermark("github:charlie", storage)).toBeNull();
  });

  it("caps readIds at 50 entries keeping the newest deduplicated IDs", () => {
    const storage = memoryStorage();
    const ids = Array.from({ length: 70 }, (_, idx) => `id-${idx}`);
    writeWatermark("alice", { lastReadAt: "2026-12-31T00:00:00.000Z", readIds: [...ids, "id-69"] }, storage);

    const read = readWatermark("alice", storage);
    expect(read?.readIds).toHaveLength(ACTIVITY_MAX_READ_IDS);
    expect(read?.readIds[0]).toBe("id-20");
    expect(read?.readIds[ACTIVITY_MAX_READ_IDS - 1]).toBe("id-69");
  });

  it("handles private mode, throwing storage, null storage, and corrupt JSON gracefully", () => {
    const throwing: StorageLike = {
      getItem: () => {
        throw new Error("QuotaExceededError");
      },
      setItem: () => {
        throw new Error("QuotaExceededError");
      },
    };

    expect(readWatermark("alice", throwing)).toBeNull();
    expect(writeWatermark("alice", { lastReadAt: "2026-12-31T00:00:00.000Z", readIds: [] }, throwing)).toBe(false);
    expect(readWatermark("alice", null)).toBeNull();
    expect(parseWatermark("not-json")).toBeNull();
    expect(parseWatermark(JSON.stringify({ lastReadAt: "not-a-date", readIds: [] }))).toBeNull();
  });
});

describe("unread calculations and badge formatting", () => {
  const wm = { lastReadAt: "2026-12-31T01:00:00.000Z", readIds: ["evt-read"] };

  it("counts only events strictly newer than lastReadAt and not in readIds", () => {
    const events = [
      makeEvent({ id: "evt-old", timestamp: "2026-12-31T00:59:59.000Z" }),
      makeEvent({ id: "evt-equal", timestamp: "2026-12-31T01:00:00.000Z" }),
      makeEvent({ id: "evt-read", timestamp: "2026-12-31T01:05:00.000Z" }),
      makeEvent({ id: "evt-new", timestamp: "2026-12-31T01:10:00.000Z" }),
    ];

    expect(isActivityUnread(events[0], wm)).toBe(false);
    expect(isActivityUnread(events[1], wm)).toBe(false);
    expect(isActivityUnread(events[2], wm)).toBe(false);
    expect(isActivityUnread(events[3], wm)).toBe(true);
    expect(countUnread(events, wm)).toBe(1);
    expect(countUnread(events, null)).toBe(0);
  });

  it("prioritizes error > warning > info > success for unread badge severity", () => {
    const infoEv = makeEvent({ id: "e1", severity: "info", timestamp: "2026-12-31T02:00:00.000Z" });
    const successEv = makeEvent({ id: "e2", severity: "success", timestamp: "2026-12-31T02:01:00.000Z" });
    const warnEv = makeEvent({ id: "e3", severity: "warning", timestamp: "2026-12-31T02:02:00.000Z" });
    const errEv = makeEvent({ id: "e4", severity: "error", timestamp: "2026-12-31T02:03:00.000Z" });

    expect(highestUnreadSeverity([successEv], wm)).toBe("success");
    expect(unreadBadgeTone(highestUnreadSeverity([successEv], wm))).toBe("info");
    expect(highestUnreadSeverity([successEv, infoEv], wm)).toBe("info");
    expect(highestUnreadSeverity([infoEv, warnEv], wm)).toBe("warning");
    expect(unreadBadgeTone("warning")).toBe("warning");
    expect(highestUnreadSeverity([infoEv, warnEv, errEv], wm)).toBe("error");
    expect(unreadBadgeTone("error")).toBe("error");
  });

  it("formats unread badge counts from 1 to 99 and caps at 99+", () => {
    expect(formatUnreadBadge(0)).toBeNull();
    expect(formatUnreadBadge(-3)).toBeNull();
    expect(formatUnreadBadge(1)).toBe("1");
    expect(formatUnreadBadge(99)).toBe("99");
    expect(formatUnreadBadge(100)).toBe("99+");
    expect(formatUnreadBadge(250)).toBe("99+");
  });

  it("marks individual events read and advances lastReadAt on markAllRead", () => {
    const ev = makeEvent({ id: "evt-new", timestamp: "2026-12-31T02:15:00.000Z" });
    const updated = markEventReadInWatermark(wm, ev);
    expect(updated.readIds).toContain("evt-new");
    expect(isActivityUnread(ev, updated)).toBe(false);

    const allRead = markAllReadInWatermark([ev], "2026-12-31T02:00:00.000Z");
    expect(allRead.lastReadAt).toBe("2026-12-31T02:15:00.000Z");
    expect(allRead.readIds).toEqual([]);
    expect(isActivityUnread(ev, allRead)).toBe(false);
  });

  it("keeps markAllReadInWatermark in the server clock domain when browser clock is ahead (+5m) or behind (-5m)", () => {
    const serverEv = makeEvent({ id: "evt-s1", timestamp: "2026-12-31T02:58:00.000Z" });
    const existing = { lastReadAt: "2026-12-31T02:50:00.000Z", readIds: ["old"] };

    // Browser clock is +5m ahead of server (03:05 vs server 03:00): must NOT jump to 03:05.
    const aheadWm = markAllReadInWatermark(
      [serverEv],
      "2026-12-31T03:05:00.000Z",
      existing,
      "2026-12-31T03:00:00.000Z",
    );
    expect(aheadWm).toEqual({ lastReadAt: "2026-12-31T03:00:00.000Z", readIds: [] });
    const nextServerEv = makeEvent({ id: "evt-s2", timestamp: "2026-12-31T03:01:00.000Z" });
    expect(isActivityUnread(nextServerEv, aheadWm)).toBe(true);

    // Browser clock is -5m behind server (02:55 vs server item 03:01): must still advance to 03:01.
    const behindWm = markAllReadInWatermark(
      [serverEv, nextServerEv],
      "2026-12-31T02:55:00.000Z",
      existing,
      "2026-12-31T03:00:00.000Z",
    );
    expect(behindWm).toEqual({ lastReadAt: "2026-12-31T03:01:00.000Z", readIds: [] });
    expect(isActivityUnread(nextServerEv, behindWm)).toBe(false);

    // Falls back to browser clock only when no server/item/existing timestamps exist.
    const fallbackWm = markAllReadInWatermark([], "2026-12-31T03:05:00.000Z", null, null);
    expect(fallbackWm).toEqual({ lastReadAt: "2026-12-31T03:05:00.000Z", readIds: [] });
  });
});

describe("navigation hrefs and deleted resource handling", () => {
  it("builds real routes for active resources and returns null for deleted resources", () => {
    expect(
      activityHref(
        makeEvent({
          resourceKind: "HibernatePlan",
          namespace: "prod ns",
          name: "core/api",
          kind: "plan.failed",
        }),
      ),
    ).toBe("/plans/prod%20ns/core%2Fapi");

    expect(
      activityHref(
        makeEvent({
          category: "connector",
          resourceKind: "CloudProvider",
          namespace: "infra",
          name: "aws-dev",
          kind: "connector.degraded",
        }),
      ),
    ).toBe("/connectors/CloudProvider/infra/aws-dev");

    expect(
      activityHref(
        makeEvent({
          category: "connector",
          resourceKind: "K8SCluster",
          namespace: "infra",
          name: "dev-eks",
          kind: "connector.recovered",
        }),
      ),
    ).toBe("/connectors/K8SCluster/infra/dev-eks");

    expect(
      activityHref(
        makeEvent({
          category: "exception",
          resourceKind: "ScheduleException",
          namespace: "staging",
          name: "release-freeze",
          kind: "exception.state_changed",
        }),
      ),
    ).toBe("/exceptions?namespace=staging&search=release-freeze");

    for (const kind of ["plan.deleted", "exception.deleted", "connector.deleted"] as const) {
      const deleted = makeEvent({ kind });
      expect(isDeletedActivity(deleted)).toBe(true);
      expect(activityHref(deleted)).toBeNull();
    }
  });
});

describe("merging, filtering, toasts, and relative times", () => {
  it("deduplicates by id, sorts newest-first, and enforces capacity", () => {
    const existing = [
      makeEvent({ id: "a", timestamp: "2026-12-31T01:00:00.000Z" }),
      makeEvent({ id: "b", timestamp: "2026-12-31T02:00:00.000Z" }),
    ];
    const incoming = [
      makeEvent({ id: "b", timestamp: "2026-12-31T02:00:00.000Z", title: "updated-b" }),
      makeEvent({ id: "c", timestamp: "2026-12-31T03:00:00.000Z" }),
    ];

    const merged = mergeActivityEvents(existing, incoming, 2);
    expect(merged.map((e) => e.id)).toEqual(["c", "b"]);
    expect(merged[1].title).toBe("updated-b");
    expect(latestActivityTimestamp(merged)).toBe("2026-12-31T03:00:00.000Z");
  });

  it("enqueues only error/warning toasts and caps stack at 3 dropping the oldest", () => {
    const info = makeEvent({ id: "i1", severity: "info" });
    const ok = makeEvent({ id: "s1", severity: "success" });
    const w1 = makeEvent({ id: "w1", severity: "warning" });
    const e1 = makeEvent({ id: "e1", severity: "error" });
    const w2 = makeEvent({ id: "w2", severity: "warning" });
    const e2 = makeEvent({ id: "e2", severity: "error" });

    expect(shouldSpawnToast(info)).toBe(false);
    expect(shouldSpawnToast(ok)).toBe(false);
    expect(shouldSpawnToast(w1)).toBe(true);
    expect(shouldSpawnToast(e1)).toBe(true);

    let stack: ActivityEvent[] = [];
    stack = enqueueToast(stack, info);
    expect(stack).toHaveLength(0);
    stack = enqueueToast(stack, w1);
    stack = enqueueToast(stack, e1);
    stack = enqueueToast(stack, w2);
    stack = enqueueToast(stack, e2);
    expect(stack.map((t) => t.id)).toEqual(["e2", "w2", "e1"]);
  });

  it("filters by category and alertsOnly", () => {
    const items = [
      makeEvent({ id: "1", category: "plan", severity: "info" }),
      makeEvent({ id: "2", category: "plan", severity: "error" }),
      makeEvent({ id: "3", category: "exception", severity: "warning" }),
      makeEvent({ id: "4", category: "connector", severity: "success" }),
    ];

    expect(hasActiveActivityFilters(DEFAULT_ACTIVITY_FILTERS)).toBe(false);
    expect(filterActivityEvents(items, { category: "plan", alertsOnly: false }).map((i) => i.id)).toEqual(["1", "2"]);
    expect(filterActivityEvents(items, { category: "all", alertsOnly: true }).map((i) => i.id)).toEqual(["2", "3"]);
    expect(filterActivityEvents(items, { category: "exception", alertsOnly: true }).map((i) => i.id)).toEqual(["3"]);
    expect(hasActiveActivityFilters({ category: "all", alertsOnly: true })).toBe(true);
  });

  it("formats relative timestamps cleanly", () => {
    const now = Date.parse("2026-12-31T12:00:00.000Z");
    expect(formatRelativeTime("2026-12-31T11:59:30.000Z", now)).toBe("just now");
    expect(formatRelativeTime("2026-12-31T11:56:00.000Z", now)).toBe("4m ago");
    expect(formatRelativeTime("2026-12-31T10:00:00.000Z", now)).toBe("2h ago");
    expect(formatRelativeTime("2026-12-28T12:00:00.000Z", now)).toBe("3d ago");
    expect(formatRelativeTime("invalid", now)).toBe("");
  });
});
