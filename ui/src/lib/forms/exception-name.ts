// Auto-generated ScheduleException naming (exception-YYYYMMDD-xxxx) and
// reason/reference annotation helpers matching the CLI and API server.

export const EXCEPTION_REASON_ANNOTATION = "hibernator.ardikabs.com/purpose";
export const EXCEPTION_REFERENCE_ANNOTATION = "hibernator.ardikabs.com/reference";

export const EXCEPTION_NAME_PATTERN = /^exception-\d{8}-[a-z0-9]{4}$/;

const SUFFIX_ALPHABET = "abcdefghijklmnopqrstuvwxyz0123456789";
const SUFFIX_LENGTH = 4;

function formatUtcDateStamp(date: Date): string {
  const year = String(date.getUTCFullYear()).padStart(4, "0");
  const month = String(date.getUTCMonth() + 1).padStart(2, "0");
  const day = String(date.getUTCDate()).padStart(2, "0");
  return `${year}${month}${day}`;
}

function generateSuffix(): string {
  const alphabetLen = SUFFIX_ALPHABET.length;
  let out = "";

  if (typeof globalThis.crypto !== "undefined" && typeof globalThis.crypto.getRandomValues === "function") {
    // Rejection sampling avoids modulo bias across the 36-char alphabet (256 - 256 % 36 = 252).
    const limit = 256 - (256 % alphabetLen);
    const buf = new Uint8Array(16);
    while (out.length < SUFFIX_LENGTH) {
      globalThis.crypto.getRandomValues(buf);
      for (let i = 0; i < buf.length && out.length < SUFFIX_LENGTH; i += 1) {
        if (buf[i] < limit) {
          out += SUFFIX_ALPHABET[buf[i] % alphabetLen];
        }
      }
    }
    return out;
  }

  for (let i = 0; i < SUFFIX_LENGTH; i += 1) {
    out += SUFFIX_ALPHABET[Math.floor(Math.random() * alphabetLen)];
  }
  return out;
}

/**
 * Generates an exception name following `exception-YYYYMMDD-xxxx` where the date
 * is in UTC and the suffix is 4 random lowercase alphanumeric characters.
 */
export function generateExceptionName(date: Date = new Date()): string {
  return `exception-${formatUtcDateStamp(date)}-${generateSuffix()}`;
}

/**
 * Generates `count` distinct exception names, optionally avoiding names already in `exclude`.
 */
export function generateUniqueExceptionNames(
  count: number,
  date: Date = new Date(),
  exclude?: Iterable<string>,
): string[] {
  if (count <= 0) {
    return [];
  }
  const seen = new Set<string>(exclude);
  const result: string[] = [];
  const maxAttempts = Math.max(count * 32, 64);
  let attempts = 0;
  while (result.length < count && attempts < maxAttempts) {
    attempts += 1;
    const candidate = generateExceptionName(date);
    if (!seen.has(candidate)) {
      seen.add(candidate);
      result.push(candidate);
    }
  }
  return result;
}

/**
 * Merges `reason` (purpose) and `reference` onto an existing annotation map without
 * touching unrelated annotations. Blank values delete their respective annotation keys.
 */
export function buildExceptionAnnotations(
  existing: Record<string, string> | undefined,
  reason: string,
  reference: string,
): Record<string, string> {
  const next: Record<string, string> = existing ? { ...existing } : {};

  const trimmedReason = reason.trim();
  if (trimmedReason) {
    next[EXCEPTION_REASON_ANNOTATION] = trimmedReason;
  } else {
    delete next[EXCEPTION_REASON_ANNOTATION];
  }

  const trimmedReference = reference.trim();
  if (trimmedReference) {
    next[EXCEPTION_REFERENCE_ANNOTATION] = trimmedReference;
  } else {
    delete next[EXCEPTION_REFERENCE_ANNOTATION];
  }

  return next;
}
