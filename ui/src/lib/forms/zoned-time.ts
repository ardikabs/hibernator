// Converting the times operators type into what Hibernator resources store.
//
// Two kinds of time appear in the forms:
// - Instants (an exception's validFrom and validUntil): the same moment in every zone, so a
//   wall time typed in any zone converts to UTC exactly.
// - Recurring windows (HH:MM start and end on days of the week), which the controller reads in
//   the plan's timezone. internal/scheduler/windows.go fires the hibernate event at start and the
//   wake event at end, both on the listed days. Moving a window to another zone shifts both
//   times by the same offset, but each can cross midnight on its own; the result is only the
//   same schedule when both move by the same number of days or the window runs every day.
import type { DayOfWeek, OffHourWindow } from "@/lib/api/types";
import { offsetMinutes, wallClockAt } from "./timezones";

export const ALL_DAYS: readonly DayOfWeek[] = ["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"];

const WALL = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.\d{1,3})?)?$/;
const HH_MM = /^([0-1]?[0-9]|2[0-3]):([0-5][0-9])$/;
const MINUTE_MS = 60_000;
const DAY_MS = 86_400_000;
const DAY_MINUTES = 1440;

export type WallToInstantResult =
  | { ok: true; iso: string }
  | { ok: false; reason: "invalid" | "nonexistent" };

interface WallParts {
  year: number;
  month: number;
  day: number;
  hour: number;
  minute: number;
}

function parseWall(value: string): WallParts | null {
  const match = WALL.exec(value.trim());
  if (!match) {
    return null;
  }
  const [year, month, day, hour, minute] = match.slice(1, 6).map(Number);
  if (hour > 23 || minute > 59) {
    return null;
  }
  const probe = new Date(Date.UTC(year, month - 1, day));
  if (probe.getUTCFullYear() !== year || probe.getUTCMonth() !== month - 1 || probe.getUTCDate() !== day) {
    return null;
  }
  return { year, month, day, hour, minute };
}

/**
 * The instant at which a zone's clocks read the given wall time (YYYY-MM-DDTHH:MM, as from a
 * datetime-local input). A time skipped when clocks jump forward is rejected; a time that
 * happens twice when clocks go back resolves to the earlier instant.
 */
export function zonedWallToInstant(value: string, tz: string): WallToInstantResult {
  const wall = parseWall(value);
  if (!wall) {
    return { ok: false, reason: "invalid" };
  }
  const asUtc = Date.UTC(wall.year, wall.month - 1, wall.day, wall.hour, wall.minute);
  const offsets = new Set([
    offsetMinutes(tz, asUtc - DAY_MS),
    offsetMinutes(tz, asUtc),
    offsetMinutes(tz, asUtc + DAY_MS),
  ]);

  const matches: number[] = [];
  for (const offset of offsets) {
    const candidate = asUtc - offset * MINUTE_MS;
    const seen = wallClockAt(tz, candidate);
    if (
      seen.year === wall.year &&
      seen.month === wall.month &&
      seen.day === wall.day &&
      seen.hour === wall.hour &&
      seen.minute === wall.minute
    ) {
      matches.push(candidate);
    }
  }
  if (matches.length === 0) {
    return { ok: false, reason: "nonexistent" };
  }
  return { ok: true, iso: new Date(Math.min(...matches)).toISOString() };
}

/** An instant as the wall time a zone's clocks show (YYYY-MM-DDTHH:MM), or "" if invalid. */
export function instantToZonedWall(iso: string, tz: string): string {
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) {
    return "";
  }
  const wall = wallClockAt(tz, ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${wall.year}-${pad(wall.month)}-${pad(wall.day)}T${pad(wall.hour)}:${pad(wall.minute)}`;
}

/** Moves each day by a number of days, wrapping the week; the result is in Monday-first order. */
export function shiftDays(days: readonly DayOfWeek[], shift: number): DayOfWeek[] {
  const moved = new Set<DayOfWeek>();
  for (const day of days) {
    const index = ALL_DAYS.indexOf(day);
    if (index >= 0) {
      moved.add(ALL_DAYS[(((index + shift) % 7) + 7) % 7]);
    }
  }
  return ALL_DAYS.filter((day) => moved.has(day));
}

/** "MON–FRI", "SUN–THU", "SAT, SUN", "every day". Runs of three or more become ranges. */
export function formatDays(days: readonly DayOfWeek[]): string {
  const included = ALL_DAYS.map((day) => days.includes(day));
  const count = included.filter(Boolean).length;
  if (count === 0) {
    return "no days";
  }
  if (count === 7) {
    return "every day";
  }
  // Start at a day that follows a gap, so a run like SUN-THU is not split at the week boundary.
  let start = included.findIndex((on, i) => on && !included[(i + 6) % 7]);
  if (start < 0) {
    start = 0;
  }
  const parts: string[] = [];
  let i = 0;
  while (i < 7) {
    const index = (start + i) % 7;
    if (!included[index]) {
      i += 1;
      continue;
    }
    let length = 1;
    while (i + length < 7 && included[(start + i + length) % 7]) {
      length += 1;
    }
    const first = ALL_DAYS[index];
    const last = ALL_DAYS[(index + length - 1) % 7];
    if (length >= 3) {
      parts.push(`${first}–${last}`);
    } else {
      for (let j = 0; j < length; j += 1) {
        parts.push(ALL_DAYS[(index + j) % 7]);
      }
    }
    i += length;
  }
  return parts.join(", ");
}

function parseHhMm(value: string): number | null {
  const match = HH_MM.exec(value.trim());
  if (!match) {
    return null;
  }
  return Number(match[1]) * 60 + Number(match[2]);
}

function formatHhMm(minutes: number): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(Math.floor(minutes / 60))}:${pad(minutes % 60)}`;
}

export interface ConvertedWindow {
  /** True when the converted window fires exactly the same hibernate and wake events. */
  exact: boolean;
  /** The window in the target zone. When not exact, its days follow the start time. */
  window: OffHourWindow;
  /** Days the hibernate event falls on in the target zone. */
  startDays: DayOfWeek[];
  /** Days the wake event falls on in the target zone. */
  endDays: DayOfWeek[];
}

/**
 * Re-expresses a window from one zone in another, using the offsets in effect at refMs.
 * Returns null when the window's times cannot be read.
 */
export function convertWindow(
  win: OffHourWindow,
  fromTz: string,
  toTz: string,
  refMs: number,
): ConvertedWindow | null {
  const start = parseHhMm(win.start);
  const end = parseHhMm(win.end);
  if (start === null || end === null) {
    return null;
  }
  const days = ALL_DAYS.filter((day) => win.daysOfWeek.includes(day));
  const delta = fromTz === toTz ? 0 : offsetMinutes(toTz, refMs) - offsetMinutes(fromTz, refMs);
  if (delta === 0) {
    return { exact: true, window: win, startDays: days, endDays: days };
  }

  const movedStart = start + delta;
  const movedEnd = end + delta;
  const startShift = Math.floor(movedStart / DAY_MINUTES);
  const endShift = Math.floor(movedEnd / DAY_MINUTES);
  const startDays = shiftDays(days, startShift);
  const endDays = shiftDays(days, endShift);
  return {
    exact: startShift === endShift || days.length === 7,
    window: {
      start: formatHhMm(((movedStart % DAY_MINUTES) + DAY_MINUTES) % DAY_MINUTES),
      end: formatHhMm(((movedEnd % DAY_MINUTES) + DAY_MINUTES) % DAY_MINUTES),
      daysOfWeek: startDays,
    },
    startDays,
    endDays,
  };
}

export interface OffsetChange {
  atMs: number;
  /** Minutes zone B is ahead of zone A before the change. */
  beforeMinutes: number;
  afterMinutes: number;
}

const MAX_SCAN_MS = 2 * 366 * DAY_MS;

/**
 * The first moment in [fromMs, untilMs] at which the gap between two zones changes (a
 * daylight-saving change in either), to the minute. Looks at most two years ahead.
 */
export function findOffsetChange(tzA: string, tzB: string, fromMs: number, untilMs: number): OffsetChange | null {
  if (!(untilMs > fromMs)) {
    return null;
  }
  const gap = (ms: number) => offsetMinutes(tzB, ms) - offsetMinutes(tzA, ms);
  const base = gap(fromMs);
  const stop = Math.min(untilMs, fromMs + MAX_SCAN_MS);

  let previous = fromMs;
  for (let probe = fromMs + DAY_MS; ; probe += DAY_MS) {
    const at = Math.min(probe, stop);
    const value = gap(at);
    if (value !== base) {
      let low = previous;
      let high = at;
      while (high - low > MINUTE_MS) {
        const mid = Math.floor((low + high) / 2 / MINUTE_MS) * MINUTE_MS;
        if (mid <= low) {
          break;
        }
        if (gap(mid) === base) {
          low = mid;
        } else {
          high = mid;
        }
      }
      return { atMs: high, beforeMinutes: base, afterMinutes: value };
    }
    if (at >= stop) {
      return null;
    }
    previous = at;
  }
}

/**
 * A window in words: "16:00–23:00, MON–FRI", or, when the hibernate and wake events fall on
 * different days, "hibernates 16:00 MON–FRI, wakes 23:00 SUN–THU".
 */
export function describeWindow(converted: ConvertedWindow): string {
  const sameDays =
    converted.startDays.length === converted.endDays.length &&
    converted.startDays.every((day) => converted.endDays.includes(day));
  if (sameDays) {
    return `${converted.window.start}–${converted.window.end}, ${formatDays(converted.startDays)}`;
  }
  return `hibernates ${converted.window.start} ${formatDays(converted.startDays)}, wakes ${converted.window.end} ${formatDays(converted.endDays)}`;
}

/** "1 hour", "30 minutes", "1 hour 30 minutes": the size of an offset change. */
export function formatShift(minutes: number): string {
  const abs = Math.abs(minutes);
  const hours = Math.floor(abs / 60);
  const rest = abs % 60;
  const parts: string[] = [];
  if (hours) {
    parts.push(`${hours} hour${hours === 1 ? "" : "s"}`);
  }
  if (rest) {
    parts.push(`${rest} minute${rest === 1 ? "" : "s"}`);
  }
  return parts.join(" ") || "0 minutes";
}
