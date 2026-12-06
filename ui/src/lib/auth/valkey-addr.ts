// Parsing of BFF_VALKEY_ADDR. It lives apart from session-store.ts so that loading the session
// configuration can validate the address without importing the Redis client.

export interface ValkeyAddress {
  host: string;
  port: number;
  username?: string;
  password?: string;
  db?: number;
  tls: boolean;
}

const SCHEME_TO_TLS: Record<string, boolean> = {
  "redis:": false,
  "valkey:": false,
  "rediss:": true,
  "valkeys:": true,
};

// Accepts what the controller and chart pass in VALKEY_ADDR (valkey://user:pass@host:port,
// valkeys:// for TLS) as well as redis://, rediss://, user:pass@host:port, host:port and a
// bare host. A path is the database number ("/" or none means 0). Credentials may be
// percent-encoded. The error never quotes the input, which may hold a password.
export function parseValkeyAddr(addr: string): ValkeyAddress {
  const invalid = () => new RangeError("invalid Valkey address");
  const trimmed = typeof addr === "string" ? addr.trim() : "";
  if (!trimmed) {
    throw invalid();
  }
  let url: URL;
  try {
    url = new URL(trimmed.includes("://") ? trimmed : `redis://${trimmed}`);
  } catch {
    throw invalid();
  }
  const tls = SCHEME_TO_TLS[url.protocol];
  const host = url.hostname.replace(/^\[(.*)\]$/, "$1");
  if (tls === undefined || !host) {
    throw invalid();
  }
  let db: number | undefined;
  if (url.pathname !== "" && url.pathname !== "/") {
    if (!/^\/\d{1,4}$/.test(url.pathname)) {
      throw invalid();
    }
    db = Number(url.pathname.slice(1));
  }
  let username: string | undefined;
  let password: string | undefined;
  try {
    username = url.username ? decodeURIComponent(url.username) : undefined;
    password = url.password ? decodeURIComponent(url.password) : undefined;
  } catch {
    throw invalid();
  }
  const parsed: ValkeyAddress = { host, port: url.port ? Number(url.port) : 6379, tls };
  if (username !== undefined) parsed.username = username;
  if (password !== undefined) parsed.password = password;
  if (db !== undefined) parsed.db = db;
  return parsed;
}
