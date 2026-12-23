// The gateway strips the sub-path (e.g. /hibernator) before the request reaches the BFF and sends it
// as X-Forwarded-Prefix, while the browser keeps seeing URLs under that prefix. Next's own basePath
// is deliberately not used; every URL the browser follows must be prefixed by hand with withBasePath.

export const FORWARDED_PREFIX_HEADER = "x-forwarded-prefix";

const SAFE_BASE_PATH = /^\/[A-Za-z0-9._~/-]+$/;

// Returns "" or "/x/y" (no trailing slash). Anything unsafe normalizes to "".
export function normalizeBasePath(raw: string | null | undefined): string {
  if (!raw) {
    return "";
  }
  const trimmed = raw.trim().replace(/\/+$/, "");
  if (!trimmed || !SAFE_BASE_PATH.test(trimmed)) {
    return "";
  }
  if (trimmed.includes("//") || trimmed.split("/").some((segment) => segment === "..")) {
    return "";
  }
  return trimmed;
}

export function withBasePath(path: string, base: string = ""): string {
  const prefix = normalizeBasePath(base);
  if (!prefix || !path.startsWith("/") || path.startsWith("//")) {
    return path;
  }
  return `${prefix}${path}`;
}

// Inverse of withBasePath for matching the browser pathname against app routes.
// Like withBasePath for a Next href: a string is prefixed, a UrlObject has its absolute internal
// pathname prefixed, anything else is returned as is.
export function withBasePathHref<H extends string | { pathname?: string | null }>(href: H, base: string = ""): H {
  if (typeof href === "string") {
    return withBasePath(href, base) as H;
  }
  if (href && typeof href === "object" && typeof href.pathname === "string") {
    return { ...href, pathname: withBasePath(href.pathname, base) };
  }
  return href;
}

export function stripBasePath(pathname: string, base: string = ""): string {
  const prefix = normalizeBasePath(base);
  if (!prefix) {
    return pathname;
  }
  if (pathname === prefix) {
    return "/";
  }
  return pathname.startsWith(`${prefix}/`) ? pathname.slice(prefix.length) : pathname;
}

// The header wins over BFF_BASE_PATH; an invalid header is ignored, not trusted partially.
export function resolveBasePath(headers: Headers, env: NodeJS.ProcessEnv = process.env): string {
  const forwarded = normalizeBasePath(headers.get(FORWARDED_PREFIX_HEADER)?.split(",")[0]);
  return forwarded || normalizeBasePath(env.BFF_BASE_PATH);
}

export const DEFAULT_ASSET_PREFIX = "/_hibernator";

// Static icons in ui/public/. Served under the fixed asset prefix (via beforeFiles rewrites in
// next.config.ts) so they ride the unauthenticated /_hibernator/* route alongside /_next/*, while
// remaining directly reachable at the root for standalone / port-forward access.
export const PUBLIC_ICON_PATHS = ["/icon.svg", "/favicon.ico", "/apple-icon.png"] as const;

// Build-time only (next.config.ts). Next assets are served from a fixed namespace so one image works
// behind a gateway under any user prefix. Unset => DEFAULT_ASSET_PREFIX; "" or "none" => no prefix.
export function resolveAssetPrefix(env: Record<string, string | undefined> = process.env): string {
  const raw = env.BFF_ASSET_PREFIX;
  if (raw === undefined) {
    return DEFAULT_ASSET_PREFIX;
  }
  const value = raw.trim();
  if (value === "" || value.toLowerCase() === "none") {
    return "";
  }
  const normalized = normalizeBasePath(value);
  if (!normalized) {
    throw new Error(`Invalid BFF_ASSET_PREFIX ${JSON.stringify(raw)}: use "none" or a path like /_hibernator (letters, digits, . _ ~ - /)`);
  }
  return normalized;
}

let clientBasePath = "";

// Written only in the browser by BasePathProvider so non-React callers (API client, refresh, sign-out) can prefix.
export function setClientBasePath(base: string): void {
  clientBasePath = normalizeBasePath(base);
}

export function getClientBasePath(): string {
  return clientBasePath;
}

// Pathname rule: the gateway strips the prefix, so SSR sees "/plans/x" while the browser (and the
// client router after hydration) may report "/hibernator/plans/x". Always run usePathname() through
// stripBasePath() before matching or reusing it, and add the prefix back only via withBasePath,
// AppLink or useAppRouter, so a path is never prefixed twice.
