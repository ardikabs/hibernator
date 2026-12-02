"use client";

import { useTimezonePreference, type TimezoneDisplayMode } from "./timezone-context";

export interface FormattedDualTimestamp {
  planText: string;
  viewerText: string;
  planTimezone: string;
  viewerTimezone: string;
  sameZone: boolean;
}

export function formatInTimezone(iso: string, timeZone: string, includeDate = true): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) {
    return iso;
  }

  const options: Intl.DateTimeFormatOptions = includeDate
    ? {
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
        timeZoneName: "short",
      }
    : {
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
        timeZoneName: "short",
      };

  try {
    return new Intl.DateTimeFormat("en-US", { ...options, timeZone }).format(date);
  } catch {
    return new Intl.DateTimeFormat("en-US", { ...options, timeZone: "UTC" }).format(date);
  }
}

export function formatDualTimestamp(
  iso: string,
  planTimezone: string,
  viewerTimezone: string,
  includeDate = true,
): FormattedDualTimestamp {
  const resolvedPlanTz = planTimezone || "UTC";
  const resolvedViewerTz = viewerTimezone || "UTC";
  const planText = formatInTimezone(iso, resolvedPlanTz, includeDate);
  const viewerText = formatInTimezone(iso, resolvedViewerTz, includeDate);
  return {
    planText,
    viewerText,
    planTimezone: resolvedPlanTz,
    viewerTimezone: resolvedViewerTz,
    sameZone: resolvedPlanTz === resolvedViewerTz || planText === viewerText,
  };
}

export function formatRelativeCountdown(inSeconds: number): string {
  if (inSeconds <= 0) {
    return "now";
  }
  const days = Math.floor(inSeconds / 86400);
  const hours = Math.floor((inSeconds % 86400) / 3600);
  const minutes = Math.floor((inSeconds % 3600) / 60);

  if (days > 0) {
    return hours > 0 ? `in ${days}d ${hours}h` : `in ${days}d`;
  }
  if (hours > 0) {
    return minutes > 0 ? `in ${hours}h ${minutes}m` : `in ${hours}h`;
  }
  if (minutes > 0) {
    return `in ${minutes}m`;
  }
  return `in ${inSeconds}s`;
}

export interface TimezoneTimestampProps {
  iso?: string;
  planTimezone: string;
  viewerTimezone?: string;
  mode?: TimezoneDisplayMode;
  includeDate?: boolean;
  inline?: boolean;
}

export function TimezoneTimestamp({
  iso,
  planTimezone,
  viewerTimezone,
  mode,
  includeDate = true,
  inline = false,
}: TimezoneTimestampProps) {
  const pref = useTimezonePreference();
  if (!iso) {
    return <span className="muted">Not recorded</span>;
  }

  const effectiveMode = mode ?? pref.mode;
  const effectiveViewerTz = viewerTimezone ?? pref.viewerTimezone;
  const formatted = formatDualTimestamp(iso, planTimezone, effectiveViewerTz, includeDate);

  if (effectiveMode === "plan") {
    return (
      <time dateTime={iso} className="tz-timestamp" title={`Plan timezone: ${formatted.planTimezone}`}>
        <span className="tz-timestamp__primary">{formatted.planText}</span>
      </time>
    );
  }

  if (effectiveMode === "viewer") {
    return (
      <time dateTime={iso} className="tz-timestamp" title={`Local timezone: ${formatted.viewerTimezone}`}>
        <span className="tz-timestamp__primary">{formatted.viewerText}</span>
      </time>
    );
  }

  return (
    <time
      dateTime={iso}
      className={`tz-timestamp${inline ? " tz-timestamp--inline" : ""}`}
      title={`Plan (${formatted.planTimezone}) / Local (${formatted.viewerTimezone})`}
    >
      <span className="tz-timestamp__primary">{formatted.planText}</span>
      {!formatted.sameZone ? (
        <span className="tz-timestamp__secondary">Local: {formatted.viewerText}</span>
      ) : null}
    </time>
  );
}
