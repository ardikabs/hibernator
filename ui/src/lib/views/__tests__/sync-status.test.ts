import { describe, expect, it } from "vitest";
import {
  createSyncClock,
  DEFAULT_SYNC_INTERVAL_MS,
  describeSyncBadge,
  describeSyncDetails,
  type SyncDetails,
} from "@/lib/views/sync-status";

const T0 = Date.UTC(2026, 11, 4, 9, 30, 0);
const fmt = (ms: number) => new Date(ms).toISOString().slice(11, 19);

describe("createSyncClock", () => {
  it("expects the next sync one default interval after the first", () => {
    const clock = createSyncClock();
    expect(clock.beat(T0)).toEqual({
      lastSyncMs: T0,
      nextSyncMs: T0 + DEFAULT_SYNC_INTERVAL_MS,
      intervalMs: DEFAULT_SYNC_INTERVAL_MS,
    });
  });

  it("learns the server's interval from two syncs in a row", () => {
    const clock = createSyncClock();
    clock.beat(T0);
    expect(clock.beat(T0 + 30_000)).toEqual({ lastSyncMs: T0 + 30_000, nextSyncMs: T0 + 60_000, intervalMs: 30_000 });
  });

  it("ignores gaps too short or too long to be the interval", () => {
    const clock = createSyncClock();
    clock.beat(T0);
    expect(clock.beat(T0 + 200).nextSyncMs).toBe(T0 + 200 + DEFAULT_SYNC_INTERVAL_MS);
    expect(clock.beat(T0 + 10 * 60_000).nextSyncMs).toBe(T0 + 10 * 60_000 + DEFAULT_SYNC_INTERVAL_MS);
  });

  it("does not measure across a reconnect, whose first sync comes at once", () => {
    const clock = createSyncClock();
    clock.beat(T0);
    clock.beat(T0 + 15_000);
    clock.reset();
    expect(clock.beat(T0 + 20_000).nextSyncMs).toBe(T0 + 35_000);
  });

  it("moves the last sync on a change without moving the next one", () => {
    const clock = createSyncClock();
    clock.beat(T0);
    expect(clock.change(T0 + 4_000)).toEqual({ lastSyncMs: T0 + 4_000, nextSyncMs: T0 + 15_000, intervalMs: 15_000 });
  });
});

const row = (details: SyncDetails, term: string) => details.rows.find((r) => r.term === term)?.value;

describe("describeSyncBadge", () => {
  it("keeps the badge to a short word per state", () => {
    expect(describeSyncBadge("connected")).toMatchObject({ tone: "ok", label: "Live" });
    expect(describeSyncBadge("connecting")).toMatchObject({ tone: "neutral", label: "Connecting…" });
    expect(describeSyncBadge("reconnecting")).toMatchObject({ tone: "warning", label: "Reconnecting…" });
    expect(describeSyncBadge("error")).toMatchObject({ tone: "error", label: "Offline" });
  });

  it("gives screen readers the connection state in words", () => {
    expect(describeSyncBadge("connected").announcement).toBe("Connected to the controller");
    expect(describeSyncBadge("reconnecting").announcement).toBe("Reconnecting to the controller");
    expect(describeSyncBadge("error").announcement).toBe("Offline");
  });
});

describe("describeSyncDetails", () => {
  const live = { status: "connected" as const, lastSyncMs: T0, nextSyncMs: T0 + 15_000, intervalMs: 15_000 };

  it("shows the connection, controller version, last sync, next sync and check-in interval while live", () => {
    const details = describeSyncDetails({ ...live, controllerVersion: "1.13.0", nowMs: T0 + 5_600 }, fmt);
    expect(row(details, "Connection")).toBe("Connected to the controller");
    expect(row(details, "Controller")).toBe("v1.13.0");
    expect(row(details, "Last synced")).toBe("09:30:00, 5 seconds ago");
    expect(row(details, "Next sync")).toBe("in 10 seconds");
    expect(row(details, "Checks in")).toBe("every 15 seconds");
    expect(details.note).toMatch(/changes appear as they happen/i);
  });

  it("normalizes already-prefixed and dev controller versions", () => {
    expect(row(describeSyncDetails({ ...live, controllerVersion: "v1.13.0", nowMs: T0 }, fmt), "Controller")).toBe("v1.13.0");
    expect(row(describeSyncDetails({ ...live, controllerVersion: "dev", nowMs: T0 }, fmt), "Controller")).toBe("dev");
  });

  it("uses the singular for one second", () => {
    const details = describeSyncDetails({ ...live, nowMs: T0 + 14_200 }, fmt);
    expect(row(details, "Next sync")).toBe("in 1 second");
    expect(row(describeSyncDetails({ ...live, nowMs: T0 + 1_000 }, fmt), "Last synced")).toBe("09:30:00, 1 second ago");
  });

  it("says just now for a sync under a second old", () => {
    expect(row(describeSyncDetails({ ...live, nowMs: T0 + 400 }, fmt), "Last synced")).toBe("09:30:00, just now");
  });

  it("says any moment once the next sync is due", () => {
    expect(row(describeSyncDetails({ ...live, nowMs: T0 + 15_000 }, fmt), "Next sync")).toBe("any moment");
    expect(row(describeSyncDetails({ ...live, nowMs: T0 + 18_000 }, fmt), "Next sync")).toBe("any moment");
  });

  it("counts older syncs in minutes", () => {
    const details = describeSyncDetails({ status: "error", lastSyncMs: T0, nowMs: T0 + 125_000 }, fmt);
    expect(row(details, "Last synced")).toBe("09:30:00, 2 minutes ago");
  });

  it("states a check-in interval of a minute or more in minutes", () => {
    expect(row(describeSyncDetails({ ...live, intervalMs: 60_000, nowMs: T0 }, fmt), "Checks in")).toBe("every minute");
    expect(row(describeSyncDetails({ ...live, intervalMs: 120_000, nowMs: T0 }, fmt), "Checks in")).toBe("every 2 minutes");
  });

  it("leaves out what it doesn't know yet", () => {
    const details = describeSyncDetails({ status: "connected", nowMs: T0 }, fmt);
    expect(details.rows.map((r) => r.term)).toEqual(["Connection"]);
  });

  it("drops the countdown and suggests what to do when the connection is lost", () => {
    const reconnecting = describeSyncDetails({ ...live, status: "reconnecting", nowMs: T0 + 3_000 }, fmt);
    expect(row(reconnecting, "Connection")).toBe("Reconnecting to the controller");
    expect(row(reconnecting, "Last synced")).toBe("09:30:00, 3 seconds ago");
    expect(row(reconnecting, "Next sync")).toBeUndefined();
    expect(reconnecting.note).toMatch(/reload/i);

    const offline = describeSyncDetails({ ...live, status: "error", nowMs: T0 + 3_000 }, fmt);
    expect(row(offline, "Connection")).toBe("Offline");
    expect(row(offline, "Next sync")).toBeUndefined();
    expect(offline.note).toMatch(/reload the page/i);

    const connecting = describeSyncDetails({ status: "connecting", nowMs: T0 }, fmt);
    expect(row(connecting, "Connection")).toBe("Connecting to the controller");
  });

  it("uses no transport jargon", () => {
    const states = ["connecting", "connected", "reconnecting", "error"] as const;
    for (const status of states) {
      const badge = describeSyncBadge(status);
      const details = describeSyncDetails({ ...live, status, nowMs: T0 + 2_000 }, fmt);
      const text = [badge.label, badge.announcement, details.note, ...details.rows.flatMap((r) => [r.term, r.value])].join(" ");
      expect(text).not.toMatch(/SSE|stream|event|heartbeat|keep-?alive/i);
    }
  });
});
