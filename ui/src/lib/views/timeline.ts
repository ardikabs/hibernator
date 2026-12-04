import type { TimelineLayer, TimelineSegment } from "@/lib/api/types";

export type TimelineRangeKey = "today" | "7d" | "30d";

export interface TimelineBounds {
  from: string;
  to: string;
  fromMs: number;
  toMs: number;
}

export interface ProjectedTimelineSegment {
  segment: TimelineSegment;
  leftPercent: number;
  widthPercent: number;
  clampedStart: string;
  clampedEnd: string;
}

export interface TimelineAxisTick {
  iso: string;
  percent: number;
  label: string;
}

const HOUR_MS = 3_600_000;
const DAY_MS = 24 * HOUR_MS;

export const TIMELINE_RANGE_LABELS: Record<TimelineRangeKey, string> = {
  today: "Today (24h)",
  "7d": "Next 7 days",
  "30d": "Next 30 days",
};

export function computeTimelineBounds(
  range: TimelineRangeKey,
  now: Date = new Date(),
): TimelineBounds {
  const startOfUtcDay = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), 0, 0, 0, 0);
  const durationDays = range === "today" ? 1 : range === "7d" ? 7 : 30;
  const fromMs = startOfUtcDay;
  const toMs = fromMs + durationDays * DAY_MS;

  return {
    from: new Date(fromMs).toISOString(),
    to: new Date(toMs).toISOString(),
    fromMs,
    toMs,
  };
}

export function projectTimelineSegments(
  segments: TimelineSegment[],
  fromIso: string,
  toIso: string,
): ProjectedTimelineSegment[] {
  const fromMs = Date.parse(fromIso);
  const toMs = Date.parse(toIso);
  const totalMs = toMs - fromMs;

  if (!Number.isFinite(fromMs) || !Number.isFinite(toMs) || totalMs <= 0) {
    return [];
  }

  const projected: ProjectedTimelineSegment[] = [];

  for (const segment of segments) {
    const startMs = Date.parse(segment.start);
    const endMs = Date.parse(segment.end);
    if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs <= startMs) {
      continue;
    }

    const clampedStartMs = Math.max(startMs, fromMs);
    const clampedEndMs = Math.min(endMs, toMs);
    if (clampedEndMs <= clampedStartMs) {
      continue;
    }

    const leftPercent = ((clampedStartMs - fromMs) / totalMs) * 100;
    const widthPercent = ((clampedEndMs - clampedStartMs) / totalMs) * 100;

    projected.push({
      segment,
      leftPercent: clampPercent(leftPercent),
      widthPercent: clampPercent(Math.min(widthPercent, 100 - clampPercent(leftPercent))),
      clampedStart: new Date(clampedStartMs).toISOString(),
      clampedEnd: new Date(clampedEndMs).toISOString(),
    });
  }

  return projected;
}

export function computeNowMarkerPercent(
  fromIso: string,
  toIso: string,
  now: Date = new Date(),
): number | null {
  const fromMs = Date.parse(fromIso);
  const toMs = Date.parse(toIso);
  const nowMs = now.getTime();
  const totalMs = toMs - fromMs;

  if (!Number.isFinite(fromMs) || !Number.isFinite(toMs) || !Number.isFinite(nowMs) || totalMs <= 0) {
    return null;
  }
  if (nowMs < fromMs || nowMs > toMs) {
    return null;
  }

  return clampPercent(((nowMs - fromMs) / totalMs) * 100);
}

export function buildTimelineTicks(
  fromIso: string,
  toIso: string,
  range: TimelineRangeKey,
): TimelineAxisTick[] {
  const fromMs = Date.parse(fromIso);
  const toMs = Date.parse(toIso);
  const totalMs = toMs - fromMs;
  if (!Number.isFinite(fromMs) || !Number.isFinite(toMs) || totalMs <= 0) {
    return [];
  }

  const stepMs =
    range === "today" ? 6 * HOUR_MS : range === "7d" ? DAY_MS : 5 * DAY_MS;

  const ticks: TimelineAxisTick[] = [];
  for (let current = fromMs; current <= toMs; current += stepMs) {
    const percent = clampPercent(((current - fromMs) / totalMs) * 100);
    const date = new Date(current);
    const label =
      range === "today"
        ? new Intl.DateTimeFormat("en-US", {
            hour: "2-digit",
            minute: "2-digit",
            hour12: false,
            timeZone: "UTC",
          }).format(date) + " UTC"
        : new Intl.DateTimeFormat("en-US", {
            month: "short",
            day: "numeric",
            timeZone: "UTC",
          }).format(date);

    ticks.push({
      iso: date.toISOString(),
      percent,
      label,
    });
  }

  return ticks;
}

export function findCurrentOrNextSegment(
  segments: TimelineSegment[],
  now: Date = new Date(),
): TimelineSegment | null {
  const nowMs = now.getTime();
  if (!Number.isFinite(nowMs)) {
    return segments[0] ?? null;
  }

  for (const segment of segments) {
    const startMs = Date.parse(segment.start);
    const endMs = Date.parse(segment.end);
    if (Number.isFinite(startMs) && Number.isFinite(endMs) && startMs <= nowMs && nowMs < endMs) {
      return segment;
    }
  }

  let earliestUpcoming: { seg: TimelineSegment; startMs: number } | null = null;
  for (const segment of segments) {
    const startMs = Date.parse(segment.start);
    if (Number.isFinite(startMs) && startMs > nowMs) {
      if (!earliestUpcoming || startMs < earliestUpcoming.startMs) {
        earliestUpcoming = { seg: segment, startMs };
      }
    }
  }

  return earliestUpcoming?.seg ?? null;
}

export function formatTimelineLayerLabel(layer: TimelineLayer): string {
  switch (layer) {
    case "base":
      return "Base hibernation";
    case "extend":
      return "Extend exception";
    case "suspend":
      return "Suspend exception (active)";
    case "replace":
      return "Replace exception";
    case "active":
      return "Active";
  }
}

function clampPercent(value: number): number {
  if (!Number.isFinite(value)) {
    return 0;
  }
  return Math.max(0, Math.min(100, Number(value.toFixed(4))));
}

/**
 * Where a pointer sits along a track, as a percentage of its width (0 to 100), or null when it
 * is outside the track or the track has no width.
 */
export function pointerPercent(clientX: number, trackLeft: number, trackWidth: number): number | null {
  if (!Number.isFinite(clientX) || !Number.isFinite(trackLeft) || !(trackWidth > 0)) {
    return null;
  }
  const offset = clientX - trackLeft;
  if (offset < 0 || offset > trackWidth) {
    return null;
  }
  return clampPercent((offset / trackWidth) * 100);
}

/** The instant at a percentage along the timeline: the inverse of computeNowMarkerPercent. */
export function percentToInstant(fromIso: string, toIso: string, percent: number): string | null {
  const fromMs = Date.parse(fromIso);
  const toMs = Date.parse(toIso);
  if (!Number.isFinite(fromMs) || !Number.isFinite(toMs) || toMs <= fromMs || !Number.isFinite(percent)) {
    return null;
  }
  const clamped = Math.max(0, Math.min(100, percent));
  return new Date(Math.round(fromMs + ((toMs - fromMs) * clamped) / 100)).toISOString();
}

export interface HoverLabelZones {
  /** The zone the hover time is shown in first. */
  primary: string;
  /** A second zone to show beside it, for the Both setting. */
  secondary?: string;
  /** True when Plan or Both was asked for but the visible plans run on different zones. */
  mixedPlanZones: boolean;
}

/**
 * The line crosses every row, so it can only use a plan zone that all visible plans share. When
 * they differ, the viewer's zone is used and the label says so.
 */
export function resolveHoverLabelZones(
  mode: "both" | "plan" | "viewer",
  viewerTz: string,
  planZones: readonly string[],
): HoverLabelZones {
  const distinct = Array.from(new Set(planZones.filter(Boolean)));
  const shared = distinct.length === 1 ? distinct[0] : undefined;
  if (mode === "viewer") {
    return { primary: viewerTz, mixedPlanZones: false };
  }
  if (!shared) {
    return { primary: viewerTz, mixedPlanZones: distinct.length > 1 };
  }
  if (mode === "plan") {
    return { primary: shared, mixedPlanZones: false };
  }
  return { primary: shared, secondary: shared === viewerTz ? undefined : viewerTz, mixedPlanZones: false };
}
