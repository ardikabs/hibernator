import { loadSessionConfig, readSession, type SessionConfig } from "@/lib/auth/session";
import { createApiTokenReader, resolveApiTokenFile, type ApiTokenReader } from "@/lib/proxy/api-token";

export type UpstreamAuthResult = { ok: true; headers: Record<string, string> } | { ok: false };

// Decides which credentials go to hibernator-api for one request, given the session cookie.
export type UpstreamAuth = (sessionCookie: string | undefined) => Promise<UpstreamAuthResult>;

// Header values must be printable ASCII, and the API rejects control characters.
const HEADER_SAFE = /^[\x20-\x7e]+$/;
const MAX_SUBJECT = 256;
const MAX_EMAIL = 320;
const MAX_GROUP = 256;
const MAX_GROUPS = 200;

function headerSafe(value: string, max: number): boolean {
  return value.length <= max && HEADER_SAFE.test(value);
}

export function createUpstreamAuth(session: SessionConfig, tokenReader: ApiTokenReader): UpstreamAuth {
  return async (cookie) => {
    if (!cookie) {
      return { ok: false };
    }

    let principal;
    try {
      principal = await readSession(cookie, session);
    } catch {
      return { ok: false };
    }
    if (!headerSafe(principal.subject, MAX_SUBJECT)) {
      return { ok: false };
    }

    // Read last: an unreadable token is a BFF fault and surfaces as an error, whereas a bad
    // session is the caller's and is simply unauthorised.
    const apiToken = await tokenReader.get();

    const headers: Record<string, string> = {
      authorization: `Bearer ${apiToken}`,
      "x-hibernator-user": principal.subject,
    };
    if (principal.email && headerSafe(principal.email, MAX_EMAIL)) {
      headers["x-hibernator-email"] = principal.email;
    }
    // The API splits on commas, so a group containing one would turn into two. Drop what cannot
    // be carried faithfully instead of altering it.
    const groups = principal.groups.filter((g) => headerSafe(g, MAX_GROUP) && !g.includes(",")).slice(0, MAX_GROUPS);
    if (groups.length > 0) {
      headers["x-hibernator-groups"] = groups.join(",");
    }
    return { ok: true, headers };
  };
}

let sharedReader: { path: string; reader: ApiTokenReader } | undefined;

// resolveUpstreamAuth builds the upstream auth from the environment. The token reader is kept
// across requests so the projected token is not re-read from disk every time; the session
// config is cheap and rebuilt each call so a changed secret or TTL takes effect.
export function resolveUpstreamAuth(env: Record<string, string | undefined> = process.env): UpstreamAuth {
  const session = loadSessionConfig(env);
  const path = resolveApiTokenFile(env);
  if (!sharedReader || sharedReader.path !== path) {
    sharedReader = { path, reader: createApiTokenReader({ path }) };
  }
  return createUpstreamAuth(session, sharedReader.reader);
}
