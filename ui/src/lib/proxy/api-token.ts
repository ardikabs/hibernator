import { readFile as fsReadFile } from "node:fs/promises";

// Where the chart mounts the projected ServiceAccount token (audience hibernator-api).
export const DEFAULT_API_TOKEN_FILE = "/var/run/secrets/hibernator/api/token";

// The kubelet rewrites a projected token well before it expires, so a cached copy is only ever
// kept for a short while, and never within the last stretch of its own lifetime.
const MAX_AGE_MS = 60_000;
const EXPIRY_MARGIN_MS = 30_000;

export interface ApiTokenReader {
  get(): Promise<string>;
}

export interface ApiTokenReaderOptions {
  path: string;
  readFile?: (path: string) => Promise<string>;
  now?: () => number;
}

export function resolveApiTokenFile(env: Record<string, string | undefined> = process.env): string {
  return env.BFF_API_TOKEN_FILE?.trim() || DEFAULT_API_TOKEN_FILE;
}

// The expiry only decides when to re-read. The API server is what validates the token.
function tokenExpiryMs(token: string): number | undefined {
  const parts = token.split(".");
  if (parts.length !== 3) {
    return undefined;
  }
  try {
    const claims = JSON.parse(Buffer.from(parts[1], "base64url").toString("utf8")) as { exp?: unknown };
    return typeof claims.exp === "number" && claims.exp > 0 ? claims.exp * 1000 : undefined;
  } catch {
    return undefined;
  }
}

export function createApiTokenReader(options: ApiTokenReaderOptions): ApiTokenReader {
  const read = options.readFile ?? ((path: string) => fsReadFile(path, "utf8"));
  const now = options.now ?? Date.now;

  let cached: { token: string; readAt: number; expiresAt?: number } | undefined;

  const usable = (entry: NonNullable<typeof cached>): boolean => {
    const t = now();
    if (entry.expiresAt === undefined) {
      return false;
    }
    return t - entry.readAt < MAX_AGE_MS && entry.expiresAt - t > EXPIRY_MARGIN_MS;
  };

  return {
    async get(): Promise<string> {
      if (cached && usable(cached)) {
        return cached.token;
      }

      let raw: string;
      try {
        raw = await read(options.path);
      } catch {
        // Keep serving the previous token only while it is still valid; otherwise fail rather
        // than send requests the API would refuse. The path is the only detail worth naming.
        if (cached?.expiresAt !== undefined && cached.expiresAt > now()) {
          return cached.token;
        }
        throw new Error(`Cannot read the API token file (BFF_API_TOKEN_FILE=${options.path})`);
      }

      const token = raw.trim();
      if (!token) {
        throw new Error(`The API token file is empty (BFF_API_TOKEN_FILE=${options.path})`);
      }
      cached = { token, readAt: now(), expiresAt: tokenExpiryMs(token) };
      return token;
    },
  };
}
