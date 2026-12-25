// What the top bar says about keeping up with the server. Changes arrive as they happen; in
// between, the server checks in on a fixed interval, and that check-in is the "sync" the
// countdown points at.
import type { FleetStreamConnectionState } from "@/components/fleet-events-context";
import { formatDisplayVersion } from "@/lib/brand";

/** The server's check-in interval (defaultKeepAliveInterval in internal/api/server). */
export const DEFAULT_SYNC_INTERVAL_MS = 15_000;
const MIN_INTERVAL_MS = 1_000;
const MAX_INTERVAL_MS = 5 * 60_000;

export interface SyncTimes {
  lastSyncMs: number;
  nextSyncMs: number;
  /** The check-in interval learned so far. */
  intervalMs: number;
}

export interface SyncClock {
  /** A check-in arrived: it is the last sync, and the next one is one interval away. */
  beat(nowMs: number): SyncTimes;
  /** A change arrived: the view is current as of now, the next check-in is unchanged. */
  change(nowMs: number): SyncTimes;
  /** The connection reopened. Its first check-in comes at once, so it can't measure the interval. */
  reset(): void;
}

/** Tracks sync times by the browser's clock, learning the interval from check-ins in a row. */
export function createSyncClock(defaultIntervalMs = DEFAULT_SYNC_INTERVAL_MS): SyncClock {
  let intervalMs = defaultIntervalMs;
  let lastBeatMs: number | undefined;
  let times: SyncTimes | undefined;
  return {
    beat(nowMs) {
      if (lastBeatMs !== undefined) {
        const gap = nowMs - lastBeatMs;
        if (gap >= MIN_INTERVAL_MS && gap <= MAX_INTERVAL_MS) {
          intervalMs = gap;
        }
      }
      lastBeatMs = nowMs;
      times = { lastSyncMs: nowMs, nextSyncMs: nowMs + intervalMs, intervalMs };
      return times;
    },
    change(nowMs) {
      times = { lastSyncMs: nowMs, nextSyncMs: times?.nextSyncMs ?? nowMs + intervalMs, intervalMs };
      return times;
    },
    reset() {
      lastBeatMs = undefined;
    },
  };
}

export type SyncTone = "ok" | "neutral" | "warning" | "error";

export interface SyncBadge {
  tone: SyncTone;
  /** The word on the badge. */
  label: string;
  /** What the polite live region says; it changes only with the connection state. */
  announcement: string;
}

const BADGES: Record<FleetStreamConnectionState, SyncBadge> = {
  connected: { tone: "ok", label: "Live", announcement: "Connected to the controller" },
  connecting: { tone: "neutral", label: "Connecting…", announcement: "Connecting to the controller" },
  reconnecting: { tone: "warning", label: "Reconnecting…", announcement: "Reconnecting to the controller" },
  error: { tone: "error", label: "Offline", announcement: "Offline" },
};

export function describeSyncBadge(status: FleetStreamConnectionState): SyncBadge {
  return BADGES[status] ?? BADGES.connecting;
}

export interface SyncInput {
  status: FleetStreamConnectionState;
  controllerVersion?: string | null;
  lastSyncMs?: number;
  nextSyncMs?: number;
  intervalMs?: number;
  nowMs: number;
}

export interface SyncDetailRow {
  term: string;
  value: string;
}

export interface SyncDetails {
  rows: SyncDetailRow[];
  note: string;
}

const plural = (n: number, unit: string) => (n === 1 ? `1 ${unit}` : `${n} ${unit}s`);

function ago(elapsedMs: number): string | undefined {
  const seconds = Math.floor(elapsedMs / 1000);
  if (seconds < 1) return "just now";
  if (seconds < 60) return `${plural(seconds, "second")} ago`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${plural(minutes, "minute")} ago`;
  return undefined;
}

function every(intervalMs: number): string {
  const seconds = Math.round(intervalMs / 1000);
  if (seconds < 60) return `every ${plural(seconds, "second")}`;
  const minutes = Math.round(seconds / 60);
  return minutes === 1 ? "every minute" : `every ${minutes} minutes`;
}

const NOTES: Record<FleetStreamConnectionState, string> = {
  connected: "Changes appear as they happen. In between, the console checks in with the controller on a schedule.",
  connecting: "Changes will appear as they happen once the console is connected.",
  reconnecting: "Lost contact with the controller. Trying again; the page refreshes once it's back. If this lasts, reload the page.",
  error: "Can't reach the controller. Reload the page to try again.",
};

/** The popover behind the badge: the connection, when the console last synced, and when it next will. */
export function describeSyncDetails(input: SyncInput, formatTime: (ms: number) => string): SyncDetails {
  const status = input.status in NOTES ? input.status : "connecting";
  const rows: SyncDetailRow[] = [{ term: "Connection", value: describeSyncBadge(status).announcement }];
  if (input.controllerVersion && input.controllerVersion.trim() !== "") {
    rows.push({ term: "Controller", value: formatDisplayVersion(input.controllerVersion) });
  }
  if (input.lastSyncMs !== undefined) {
    const relative = ago(input.nowMs - input.lastSyncMs);
    const time = formatTime(input.lastSyncMs);
    rows.push({ term: "Last synced", value: relative ? `${time}, ${relative}` : time });
  }
  if (status === "connected") {
    if (input.nextSyncMs !== undefined) {
      const seconds = Math.ceil((input.nextSyncMs - input.nowMs) / 1000);
      rows.push({ term: "Next sync", value: seconds > 0 ? `in ${plural(seconds, "second")}` : "any moment" });
    }
    if (input.intervalMs !== undefined) {
      rows.push({ term: "Checks in", value: every(input.intervalMs) });
    }
  }
  return { rows, note: NOTES[status] };
}
