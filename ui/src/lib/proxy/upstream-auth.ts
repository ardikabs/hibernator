import { loadSessionConfig, readSession, type SessionConfig } from "@/lib/auth/session";
import {
  AuthProxyAuthError,
  headerSafe,
  MAX_EMAIL,
  MAX_GROUP,
  MAX_GROUPS,
  MAX_SUBJECT,
  loadAuthProxyConfig,
  resolveAuthProxyVerifier,
  type AuthProxyVerifier,
} from "@/lib/auth/auth-proxy";
import { createApiTokenReader, resolveApiTokenFile, type ApiTokenReader } from "@/lib/proxy/api-token";

export type UpstreamAuthResult =
  | { ok: true; headers: Record<string, string> }
  | { ok: false; status?: 401 | 403; message?: string };

// Decides which credentials go to hibernator-api for one request. The legacy path uses the session
// cookie; auth-proxy mode verifies the Authorization header of the incoming `request`.
// A thrown error means the BFF itself cannot authenticate (503).
export type UpstreamAuth = (sessionCookie: string | undefined, request?: Request) => Promise<UpstreamAuthResult>;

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

export function buildCuratedHeaders(
  principal: { subject: string; email: string; groups: string[] },
  apiToken: string,
): Record<string, string> {
  // hibernator-api splits X-Hibernator-Groups on "," only, so a group containing one would be read
  // as several, which could grant a role the user does not hold. Drop it.
  const groups = principal.groups
    .filter((g) => headerSafe(g, MAX_GROUP) && !g.includes(","))
    .slice(0, MAX_GROUPS);
  return {
    authorization: `Bearer ${apiToken}`,
    "x-hibernator-user": principal.subject,
    "x-hibernator-email": principal.email,
    // Always set, even when empty, so a client-supplied value can never survive.
    "x-hibernator-groups": groups.join(","),
  };
}

export function createAuthProxyUpstreamAuth(
  verifier: AuthProxyVerifier,
  tokenReader: ApiTokenReader,
): UpstreamAuth {
  return async (_cookie, request) => {
    if (!request) {
      return { ok: false, status: 401, message: "missing request" };
    }
    let principal;
    try {
      principal = await verifier.verify(request.headers);
    } catch (err) {
      if (err instanceof AuthProxyAuthError) {
        return { ok: false, status: err.status, message: err.message };
      }
      throw err;
    }
    const apiToken = await tokenReader.get();
    return { ok: true, headers: buildCuratedHeaders(principal, apiToken) };
  };
}

let sharedReader: { path: string; reader: ApiTokenReader } | undefined;

// resolveUpstreamAuth builds the upstream auth from the environment. The token reader is kept
// across requests so the projected token is not re-read from disk every time; the session
// config is cheap and rebuilt each call so a changed secret or TTL takes effect.
export function resolveUpstreamAuth(env: Record<string, string | undefined> = process.env): UpstreamAuth {
  const path = resolveApiTokenFile(env);
  if (!sharedReader || sharedReader.path !== path) {
    sharedReader = { path, reader: createApiTokenReader({ path }) };
  }
  const config = loadAuthProxyConfig(env as NodeJS.ProcessEnv);
  if (config) {
    const verifier = resolveAuthProxyVerifier(env as NodeJS.ProcessEnv);
    if (!verifier) {
      throw new Error("auth-proxy verifier unavailable");
    }
    return createAuthProxyUpstreamAuth(verifier, sharedReader.reader);
  }
  return createUpstreamAuth(loadSessionConfig(env), sharedReader.reader);
}
