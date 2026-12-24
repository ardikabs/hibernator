import type { ExceptionType, OffHourWindow } from "@/lib/api/types";

// Client-side copies of the HibernatePlan/ScheduleException CRD markers and the
// admission webhook rules (internal/validationwebhook). They catch mistakes
// before submit; the webhook stays the authority.

// OffHourWindow start/end pattern, shared by the CRD and both validators.
const HH_MM_PATTERN = /^([0-1]?[0-9]|2[0-3]):[0-5][0-9]$/;

// ScheduleExceptionSpec.LeadTime CRD pattern. The CRD rejects anything outside it before
// the webhook's time.ParseDuration check runs, so this is the effective rule; a test keeps
// it equal to the marker in api/v1alpha1/scheduleexception_types.go.
export const LEAD_TIME_PATTERN = /^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$/;

// Behavior.Retries CRD bounds.
export const MIN_RETRIES = 0;
export const MAX_RETRIES = 10;

export function validateScheduleWindow(window: OffHourWindow, label: string): string | undefined {
  const start = window.start.trim();
  const end = window.end.trim();
  if (!start || !end) {
    return `${label} requires both start and end times (HH:MM).`;
  }
  if (!HH_MM_PATTERN.test(start)) {
    return `${label} start "${start}" must be in HH:MM format (e.g. 20:00).`;
  }
  if (!HH_MM_PATTERN.test(end)) {
    return `${label} end "${end}" must be in HH:MM format (e.g. 06:00).`;
  }
  // The webhook compares the raw strings, so "8:00" and "08:00" count as different.
  if (start === end) {
    return `${label} start and end times must be different.`;
  }
  if (window.daysOfWeek.length === 0) {
    return `${label} requires at least one day of the week.`;
  }
  return undefined;
}

export function parseRetries(raw: string): { value?: number; error?: string } {
  const trimmed = raw.trim();
  if (!trimmed) {
    return {};
  }
  const value = Number(trimmed);
  if (!Number.isInteger(value) || value < MIN_RETRIES || value > MAX_RETRIES) {
    return { error: `Retries must be an integer between ${MIN_RETRIES} and ${MAX_RETRIES}.` };
  }
  return { value };
}

// The webhook rejects leadTime on any type other than awake (or deprecated alias suspend).
export function leadTimeApplies(type: ExceptionType): boolean {
  return type === "awake" || type === "suspend";
}

/** Returns the leadTime to send, or nothing when it does not apply or is blank. */
export function resolveLeadTime(
  type: ExceptionType,
  raw: string,
): { value?: string; error?: string } {
  const trimmed = raw.trim();
  if (!leadTimeApplies(type) || !trimmed) {
    return {};
  }
  if (!LEAD_TIME_PATTERN.test(trimmed)) {
    return { error: "Lead time must be a duration such as 30m, 1h or 90s." };
  }
  return { value: trimmed };
}
