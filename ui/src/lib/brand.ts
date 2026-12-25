// The name the UI shows for itself: the browser tab, the top bar and the sign-in card.
// Components and infrastructure keep the plain names (hibernator-ui, hibernator-api).
export const PRODUCT_NAME = "Hibernator Console";

/**
 * Normalizes a build or controller version string for display.
 * Numeric semver strings get a single leading "v" (e.g. "1.13.0" -> "v1.13.0");
 * "dev" and empty/unknown strings return "dev".
 */
export function formatDisplayVersion(raw?: string | null): string {
  const trimmed = raw?.trim() ?? "";
  if (!trimmed || trimmed.toLowerCase() === "dev" || trimmed.toLowerCase() === "unknown") {
    return "dev";
  }
  if (trimmed.startsWith("v")) {
    return trimmed;
  }
  if (/^\d/.test(trimmed)) {
    return `v${trimmed}`;
  }
  return trimmed;
}

/** Display version of the UI bundle, injected at build time via NEXT_PUBLIC_APP_VERSION. */
export const UI_VERSION = formatDisplayVersion(process.env.NEXT_PUBLIC_APP_VERSION);
