// Values from <input type="datetime-local">, which the exception form labels as UTC.
const LOCAL_MINUTES = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/;
const LOCAL_SECONDS = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,3})?$/;
const ZONED = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d{1,9})?)?(Z|[+-]\d{2}:\d{2})$/;

// Date rolls impossible days over (Feb 31 becomes Mar 3), so check the
// calendar date as written before handing the string to Date.
function isRealCalendarDate(value: string): boolean {
  const year = Number(value.slice(0, 4));
  const month = Number(value.slice(5, 7));
  const day = Number(value.slice(8, 10));
  const probe = new Date(Date.UTC(year, month - 1, day));
  return (
    probe.getUTCFullYear() === year &&
    probe.getUTCMonth() === month - 1 &&
    probe.getUTCDate() === day
  );
}

export function isoToDatetimeLocal(iso?: string): string {
  if (!iso) {
    return "";
  }
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) {
    return iso;
  }
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())}T${pad(date.getUTCHours())}:${pad(date.getUTCMinutes())}`;
}

/**
 * Converts a datetime-local value to an RFC3339 UTC timestamp. Values without a
 * zone are read as UTC. Anything else returns "" rather than reaching
 * new Date(string), which would read it in the browser's local timezone.
 */
export function datetimeLocalToRfc3339(value: string): string {
  const trimmed = value.trim();
  if (!trimmed) {
    return "";
  }

  let candidate: string;
  if (ZONED.test(trimmed)) {
    candidate = trimmed;
  } else if (LOCAL_MINUTES.test(trimmed)) {
    candidate = `${trimmed}:00Z`;
  } else if (LOCAL_SECONDS.test(trimmed)) {
    candidate = `${trimmed}Z`;
  } else {
    return "";
  }

  if (!isRealCalendarDate(trimmed) || Number(trimmed.slice(11, 13)) > 23) {
    return "";
  }
  const parsed = new Date(candidate);
  return Number.isNaN(parsed.getTime()) ? "" : parsed.toISOString();
}
