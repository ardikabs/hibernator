import type { OAuthProvider } from "@/lib/auth/providers";

export interface HeaderReader {
  get(name: string): string | null;
}

// A hostname is dot-separated labels that start and end with a letter, digit or
// underscore (compose service names use it) and may hold hyphens between; one
// trailing dot (an absolute name) is allowed. An IPv6 literal is bracketed and
// must contain a colon and at least one hex digit. Either takes an optional port.
// Anything else ("/", "@", whitespace, "\\", "?", "#", ".", "..", "-") could smuggle
// a path or userinfo into the OAuth redirect_uri or yield a meaningless one.
const LABEL = "[A-Za-z0-9_](?:[A-Za-z0-9_-]*[A-Za-z0-9_])?";
const HOST_PATTERN = new RegExp(
  `^(?:${LABEL}(?:\\.${LABEL})*\\.?|\\[(?=[0-9A-Fa-f.]*:)[0-9A-Fa-f:.]*[0-9A-Fa-f][0-9A-Fa-f:.]*\\])(?::(\\d{1,5}))?$`,
);

function firstListValue(raw: string | null): string {
  if (!raw) {
    return "";
  }
  return raw.split(",")[0].trim();
}

function validProto(raw: string): "http" | "https" | null {
  return raw === "http" || raw === "https" ? raw : null;
}

function validHost(raw: string): string | null {
  const match = HOST_PATTERN.exec(raw);
  if (!match) {
    return null;
  }
  if (match[1] !== undefined && Number(match[1]) > 65535) {
    return null;
  }
  return raw;
}

// resolvePublicOrigin returns the browser-facing origin of the BFF. Behind an
// Ingress, Next.js standalone sees request.url as http://0.0.0.0:<port>, which
// would produce an unusable OAuth redirect_uri. Precedence: BFF_PUBLIC_URL,
// then X-Forwarded-Proto + X-Forwarded-Host, then Host, then request.url.
// The forwarded headers are only as trustworthy as the proxy in front of the
// BFF; set BFF_PUBLIC_URL in production to remove that dependency.
export function resolvePublicOrigin(
  requestUrl: string,
  headers: HeaderReader,
  env: NodeJS.ProcessEnv = process.env,
): string {
  const configured = env.BFF_PUBLIC_URL?.trim();
  if (configured) {
    return configured.replace(/\/+$/, "");
  }

  const fallback = new URL(requestUrl);
  const proto =
    validProto(firstListValue(headers.get("x-forwarded-proto"))) ??
    validProto(fallback.protocol.replace(/:$/, "")) ??
    "http";
  for (const header of ["x-forwarded-host", "host"]) {
    const origin = originFor(proto, validHost(firstListValue(headers.get(header))));
    if (origin) {
      return origin;
    }
  }
  return fallback.origin;
}

// originFor serializes through URL so equivalent hosts ("UI.example.com:443"
// and "ui.example.com") yield the same redirect_uri, which the provider
// compares byte for byte. Hosts URL rejects (e.g. "[1:2]") return null.
function originFor(proto: string, host: string | null): string | null {
  if (!host) {
    return null;
  }
  try {
    return new URL(`${proto}://${host}`).origin;
  } catch {
    return null;
  }
}

// buildCallbackUrl is shared by the login and callback routes: the provider
// rejects the code exchange unless both redirect_uri values match exactly.
export function buildCallbackUrl(
  requestUrl: string,
  headers: HeaderReader,
  provider: OAuthProvider,
  env: NodeJS.ProcessEnv = process.env,
): string {
  return `${resolvePublicOrigin(requestUrl, headers, env)}/api/auth/callback/${provider}`;
}
