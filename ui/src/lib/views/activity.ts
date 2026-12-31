import type {
  ActivityCategory,
  ActivityEvent,
  ActivitySeverity,
} from "@/lib/api/types";

export const ACTIVITY_WATERMARK_KEY_PREFIX = "hibernator.activity.watermark.v1:";
export const ACTIVITY_MAX_READ_IDS = 50;
export const ACTIVITY_MAX_ITEMS = 200;
export const ACTIVITY_MAX_TOASTS = 3;
export const ACTIVITY_WARNING_TOAST_MS = 10_000;

export interface ActivityWatermark {
  lastReadAt: string;
  readIds: string[];
}

export type ActivityCategoryFilter = "all" | ActivityCategory;

export interface ActivityFilterState {
  category: ActivityCategoryFilter;
  alertsOnly: boolean;
}

export const DEFAULT_ACTIVITY_FILTERS: ActivityFilterState = {
  category: "all",
  alertsOnly: false,
};

export type StorageLike = Pick<Storage, "getItem" | "setItem">;

export function watermarkStorageKey(subject: string): string {
  return `${ACTIVITY_WATERMARK_KEY_PREFIX}${subject}`;
}

function getDefaultStorage(): StorageLike | null {
  if (typeof window === "undefined") {
    return null;
  }
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

function normalizeReadIds(ids: readonly string[]): string[] {
  const seen = new Set<string>();
  const deduped: string[] = [];
  for (const id of ids) {
    if (typeof id === "string" && id !== "" && !seen.has(id)) {
      seen.add(id);
      deduped.push(id);
    }
  }
  if (deduped.length <= ACTIVITY_MAX_READ_IDS) {
    return deduped;
  }
  return deduped.slice(deduped.length - ACTIVITY_MAX_READ_IDS);
}

export function parseWatermark(raw: string | null): ActivityWatermark | null {
  if (!raw) {
    return null;
  }
  try {
    const parsed = JSON.parse(raw) as Partial<ActivityWatermark>;
    if (typeof parsed.lastReadAt !== "string" || Number.isNaN(Date.parse(parsed.lastReadAt))) {
      return null;
    }
    const readIds = Array.isArray(parsed.readIds)
      ? normalizeReadIds(parsed.readIds.filter((item): item is string => typeof item === "string"))
      : [];
    return {
      lastReadAt: parsed.lastReadAt,
      readIds,
    };
  } catch {
    return null;
  }
}

export function readWatermark(
  subject: string,
  storage?: StorageLike | null,
): ActivityWatermark | null {
  if (!subject) {
    return null;
  }
  const store = storage === undefined ? getDefaultStorage() : storage;
  if (!store) {
    return null;
  }
  try {
    return parseWatermark(store.getItem(watermarkStorageKey(subject)));
  } catch {
    return null;
  }
}

export function writeWatermark(
  subject: string,
  watermark: ActivityWatermark,
  storage?: StorageLike | null,
): boolean {
  if (!subject || Number.isNaN(Date.parse(watermark.lastReadAt))) {
    return false;
  }
  const store = storage === undefined ? getDefaultStorage() : storage;
  if (!store) {
    return false;
  }
  const normalized: ActivityWatermark = {
    lastReadAt: watermark.lastReadAt,
    readIds: normalizeReadIds(watermark.readIds),
  };
  try {
    store.setItem(watermarkStorageKey(subject), JSON.stringify(normalized));
    return true;
  } catch {
    return false;
  }
}

export function isActivityUnread(
  ev: ActivityEvent,
  watermark: ActivityWatermark | null,
): boolean {
  if (!watermark) {
    return false;
  }
  const eventMs = Date.parse(ev.timestamp);
  const watermarkMs = Date.parse(watermark.lastReadAt);
  if (Number.isNaN(eventMs) || Number.isNaN(watermarkMs)) {
    return false;
  }
  return eventMs > watermarkMs && !watermark.readIds.includes(ev.id);
}

export function countUnread(
  items: readonly ActivityEvent[],
  watermark: ActivityWatermark | null,
): number {
  if (!watermark) {
    return 0;
  }
  let count = 0;
  for (const item of items) {
    if (isActivityUnread(item, watermark)) {
      count += 1;
    }
  }
  return count;
}

const SEVERITY_RANK: Record<ActivitySeverity, number> = {
  error: 4,
  warning: 3,
  info: 2,
  success: 1,
};

export function highestUnreadSeverity(
  items: readonly ActivityEvent[],
  watermark: ActivityWatermark | null,
): ActivitySeverity | null {
  if (!watermark) {
    return null;
  }
  let best: ActivitySeverity | null = null;
  let bestRank = 0;
  for (const item of items) {
    if (!isActivityUnread(item, watermark)) {
      continue;
    }
    const rank = SEVERITY_RANK[item.severity] ?? 0;
    if (rank > bestRank) {
      best = item.severity;
      bestRank = rank;
      if (best === "error") {
        return best;
      }
    }
  }
  return best;
}

export type UnreadBadgeTone = "error" | "warning" | "info";

export function unreadBadgeTone(severity: ActivitySeverity | null): UnreadBadgeTone {
  if (severity === "error") {
    return "error";
  }
  if (severity === "warning") {
    return "warning";
  }
  return "info";
}

export function formatUnreadBadge(count: number): string | null {
  if (count <= 0) {
    return null;
  }
  if (count > 99) {
    return "99+";
  }
  return String(count);
}

export function markEventReadInWatermark(
  watermark: ActivityWatermark,
  ev: ActivityEvent,
): ActivityWatermark {
  if (!isActivityUnread(ev, watermark)) {
    return watermark;
  }
  return {
    lastReadAt: watermark.lastReadAt,
    readIds: normalizeReadIds([...watermark.readIds, ev.id]),
  };
}

export function markAllReadInWatermark(
  items: readonly ActivityEvent[],
  fallbackIso: string = new Date().toISOString(),
  existingWatermark?: ActivityWatermark | null,
  serverTimestampIso?: string | null,
): ActivityWatermark {
  let maxMs = -Infinity;
  let maxIso: string | null = null;

  const consider = (iso: string | null | undefined) => {
    if (!iso) {
      return;
    }
    const ms = Date.parse(iso);
    if (!Number.isNaN(ms) && ms > maxMs) {
      maxMs = ms;
      maxIso = iso;
    }
  };

  consider(existingWatermark?.lastReadAt);
  consider(serverTimestampIso);
  for (const item of items) {
    consider(item.timestamp);
  }

  if (maxIso === null) {
    const fallbackMs = Date.parse(fallbackIso);
    maxIso = Number.isNaN(fallbackMs) ? new Date().toISOString() : fallbackIso;
  }

  return {
    lastReadAt: maxIso,
    readIds: [],
  };
}

export function mergeActivityEvents(
  existing: readonly ActivityEvent[],
  incoming: readonly ActivityEvent[],
  cap: number = ACTIVITY_MAX_ITEMS,
): ActivityEvent[] {
  const byId = new Map<string, ActivityEvent>();
  for (const ev of incoming) {
    if (ev.id && !byId.has(ev.id)) {
      byId.set(ev.id, ev);
    }
  }
  for (const ev of existing) {
    if (ev.id && !byId.has(ev.id)) {
      byId.set(ev.id, ev);
    }
  }
  const merged = Array.from(byId.values());
  merged.sort((a, b) => {
    const aMs = Date.parse(a.timestamp);
    const bMs = Date.parse(b.timestamp);
    const safeA = Number.isNaN(aMs) ? 0 : aMs;
    const safeB = Number.isNaN(bMs) ? 0 : bMs;
    return safeB - safeA;
  });
  return merged.slice(0, cap);
}

export function latestActivityTimestamp(items: readonly ActivityEvent[]): string | undefined {
  let maxMs = -Infinity;
  let latest: string | undefined;
  for (const item of items) {
    const ms = Date.parse(item.timestamp);
    if (!Number.isNaN(ms) && ms > maxMs) {
      maxMs = ms;
      latest = item.timestamp;
    }
  }
  return latest;
}

export function shouldSpawnToast(ev: ActivityEvent): boolean {
  return ev.severity === "error" || ev.severity === "warning";
}

export function enqueueToast(
  existing: readonly ActivityEvent[],
  incoming: ActivityEvent,
  maxToasts: number = ACTIVITY_MAX_TOASTS,
): ActivityEvent[] {
  if (!shouldSpawnToast(incoming)) {
    return [...existing];
  }
  const withoutDup = existing.filter((item) => item.id !== incoming.id);
  const next = [incoming, ...withoutDup];
  return next.slice(0, maxToasts);
}

export function isDeletedActivity(ev: ActivityEvent): boolean {
  return ev.kind.endsWith(".deleted");
}

export function activityHref(ev: ActivityEvent): string | null {
  if (isDeletedActivity(ev)) {
    return null;
  }
  if (!ev.namespace || !ev.name) {
    return null;
  }
  switch (ev.resourceKind) {
    case "HibernatePlan":
      return `/plans/${encodeURIComponent(ev.namespace)}/${encodeURIComponent(ev.name)}`;
    case "CloudProvider":
    case "K8SCluster":
      return `/connectors/${encodeURIComponent(ev.resourceKind)}/${encodeURIComponent(ev.namespace)}/${encodeURIComponent(ev.name)}`;
    case "ScheduleException":
      return `/exceptions?namespace=${encodeURIComponent(ev.namespace)}&search=${encodeURIComponent(ev.name)}`;
    default:
      return null;
  }
}

export function filterActivityEvents(
  items: readonly ActivityEvent[],
  filters: ActivityFilterState,
): ActivityEvent[] {
  return items.filter((ev) => {
    if (filters.category !== "all" && ev.category !== filters.category) {
      return false;
    }
    if (filters.alertsOnly && ev.severity !== "warning" && ev.severity !== "error") {
      return false;
    }
    return true;
  });
}

export function hasActiveActivityFilters(filters: ActivityFilterState): boolean {
  return filters.category !== "all" || filters.alertsOnly;
}

export function formatRelativeTime(iso: string, nowMs: number = Date.now()): string {
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) {
    return "";
  }
  const diffSeconds = Math.floor((nowMs - ts) / 1000);
  if (diffSeconds < 60) {
    return "just now";
  }
  const minutes = Math.floor(diffSeconds / 60);
  if (minutes < 60) {
    return `${minutes}m ago`;
  }
  const hours = Math.floor(minutes / 60);
  if (hours < 24) {
    return `${hours}h ago`;
  }
  const days = Math.floor(hours / 24);
  return `${days}d ago`;
}
