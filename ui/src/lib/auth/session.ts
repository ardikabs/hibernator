import { parseValkeyAddr } from "@/lib/auth/valkey-addr";
import { SignJWT, errors, jwtVerify, type JWTPayload } from "jose";

// The session cookie. After OAuth the BFF knows who the user is, and keeps that in a signed,
// short-lived cookie. The signing key (BFF_SESSION_SECRET) belongs to the BFF alone: hibernator-api
// never sees the cookie or the key. To the API the BFF is its own Kubernetes ServiceAccount, and
// it names the signed-in user in headers (see upstream-auth.ts).

export interface SessionIdentity {
  subject: string;
  email?: string;
  groups: string[];
}

export interface SessionPrincipal {
  subject: string;
  email: string;
  groups: string[];
  expiresAt: Date;
  // Set in refresh mode: the id of the server-side session this cookie was issued for.
  sid?: string;
}

export interface SessionConfig {
  secret: string;
  // Access cookie lifetime.
  ttlSeconds: number;
  // Access cookie lifetime used when Valkey is unreachable and best-effort fallback issues a fixed cookie.
  fallbackTtlSeconds: number;
  // Refresh mode only: how long a session may sit unused, and the absolute session lifetime.
  idleTimeoutSeconds: number;
  maxAgeSeconds: number;
  // Set exactly when refresh mode is on. May carry credentials, so never log or echo it.
  valkeyAddr?: string;
  // Refresh mode only: when true, an unreachable session store fails closed with 503 and sid-less
  // cookies are rejected. When false (default), sign-in falls back to a fixed cookie on outage.
  enforceServerSession: boolean;
  // For tests.
  now?: () => Date;
}

const DEFAULT_TTL_SECONDS = 900;
const DEFAULT_REFRESH_TTL_SECONDS = 300;
const DEFAULT_IDLE_TIMEOUT_SECONDS = 86400; // 1 day
const DEFAULT_MAX_AGE_SECONDS = 604800; // 7 days
const MAX_TTL_SECONDS = 86400; // 1 day
const MAX_MAX_AGE_SECONDS = 2592000; // 30 days
const MIN_SESSION_SECRET_LENGTH = 32;

// A session cookie must never be mistaken for an API credential, so it has its own issuer and
// audience, which no token for hibernator-api carries.
const SESSION_ISSUER = "hibernator-ui-session";
const SESSION_AUDIENCE = "hibernator-ui-session";

// The messages below name the variable and never its value.
function parseSeconds(raw: string | undefined, name: string, fallback: number): number {
  const value = raw?.trim();
  if (!value) {
    return fallback;
  }
  if (!/^\d+$/.test(value)) {
    throw new Error(`Invalid ${name} value`);
  }
  const parsed = Number.parseInt(value, 10);
  if (!Number.isSafeInteger(parsed) || parsed <= 0) {
    throw new Error(`Invalid ${name} value`);
  }
  return parsed;
}

function parseBool(raw: string | undefined, name: string, fallback: boolean): boolean {
  const value = raw?.trim().toLowerCase();
  if (!value) {
    return fallback;
  }
  if (value === "true") {
    return true;
  }
  if (value === "false") {
    return false;
  }
  throw new Error(`Invalid ${name} value`);
}

export function refreshEnabled(config: SessionConfig): boolean {
  return Boolean(config.valkeyAddr);
}

export function loadSessionConfig(env: Record<string, string | undefined> = process.env): SessionConfig {
  const secret = env.BFF_SESSION_SECRET;
  if (!secret || secret.trim() === "") {
    throw new Error("BFF_SESSION_SECRET is required");
  }
  if (secret.length < MIN_SESSION_SECRET_LENGTH) {
    throw new Error(`BFF_SESSION_SECRET must be at least ${MIN_SESSION_SECRET_LENGTH} characters`);
  }

  const valkeyAddr = env.BFF_VALKEY_ADDR?.trim() || undefined;
  if (valkeyAddr) {
    // A malformed address would otherwise surface at first use as an unhandled error. Fail the
    // configuration instead, and keep the address (which may hold a password) out of the message.
    try {
      parseValkeyAddr(valkeyAddr);
    } catch {
      throw new Error("BFF_VALKEY_ADDR is not a valid Valkey address");
    }
  }
  const hasExplicitTtl = Boolean(env.BFF_SESSION_TTL_SECONDS?.trim());
  const ttlSeconds = parseSeconds(
    env.BFF_SESSION_TTL_SECONDS,
    "BFF_SESSION_TTL_SECONDS",
    valkeyAddr ? DEFAULT_REFRESH_TTL_SECONDS : DEFAULT_TTL_SECONDS,
  );
  if (ttlSeconds > MAX_TTL_SECONDS) {
    throw new Error(`BFF_SESSION_TTL_SECONDS must be at most ${MAX_TTL_SECONDS}`);
  }
  const fallbackTtlSeconds = hasExplicitTtl ? ttlSeconds : DEFAULT_TTL_SECONDS;

  // Idle, cap and Valkey enforcement only matter when refresh is on; in fixed mode they keep
  // their defaults unread, so a deployment without Valkey is judged by its access lifetime alone.
  if (!valkeyAddr) {
    return {
      secret,
      ttlSeconds,
      fallbackTtlSeconds,
      idleTimeoutSeconds: DEFAULT_IDLE_TIMEOUT_SECONDS,
      maxAgeSeconds: DEFAULT_MAX_AGE_SECONDS,
      enforceServerSession: false,
    };
  }

  const enforceServerSession = parseBool(env.BFF_ENFORCE_SERVER_SESSION, "BFF_ENFORCE_SERVER_SESSION", false);
  const idleTimeoutSeconds = parseSeconds(
    env.BFF_SESSION_IDLE_TIMEOUT_SECONDS,
    "BFF_SESSION_IDLE_TIMEOUT_SECONDS",
    DEFAULT_IDLE_TIMEOUT_SECONDS,
  );
  const maxAgeSeconds = parseSeconds(
    env.BFF_SESSION_MAX_AGE_SECONDS,
    "BFF_SESSION_MAX_AGE_SECONDS",
    DEFAULT_MAX_AGE_SECONDS,
  );
  if (idleTimeoutSeconds < ttlSeconds) {
    throw new Error("BFF_SESSION_IDLE_TIMEOUT_SECONDS must not be shorter than BFF_SESSION_TTL_SECONDS");
  }
  if (maxAgeSeconds > MAX_MAX_AGE_SECONDS) {
    throw new Error(`BFF_SESSION_MAX_AGE_SECONDS must be at most ${MAX_MAX_AGE_SECONDS}`);
  }
  if (maxAgeSeconds < idleTimeoutSeconds) {
    throw new Error("BFF_SESSION_MAX_AGE_SECONDS must not be shorter than BFF_SESSION_IDLE_TIMEOUT_SECONDS");
  }
  return {
    secret,
    ttlSeconds,
    fallbackTtlSeconds,
    idleTimeoutSeconds,
    maxAgeSeconds,
    valkeyAddr,
    enforceServerSession,
  };
}

function signingKey(config: SessionConfig): Uint8Array {
  // Refuse an empty key here too, so a caller that builds a config by hand cannot sign cookies
  // with a publicly known secret.
  if (!config.secret) {
    throw new Error("BFF_SESSION_SECRET is required");
  }
  return new TextEncoder().encode(config.secret);
}

export async function issueSession(
  identity: SessionIdentity,
  config: SessionConfig,
  sid?: string,
): Promise<{ token: string; ttlSeconds: number }> {
  const subject = identity.subject.trim();
  if (!subject) {
    throw new Error("Cannot issue a session with an empty subject");
  }

  const now = config.now ? config.now() : new Date();
  const iat = Math.floor(now.getTime() / 1000);
  const groups = Array.from(new Set(identity.groups.map((g) => g.trim()).filter(Boolean))).sort();

  const payload: { email?: string; groups: string[]; sid?: string } = { groups };
  if (sid) {
    payload.sid = sid;
  }
  if (identity.email && identity.email.trim() !== "") {
    payload.email = identity.email.trim();
  }

  const token = await new SignJWT(payload)
    .setProtectedHeader({ alg: "HS256", typ: "JWT" })
    .setSubject(subject)
    .setIssuer(SESSION_ISSUER)
    .setAudience(SESSION_AUDIENCE)
    .setIssuedAt(iat)
    .setExpirationTime(iat + config.ttlSeconds)
    .sign(signingKey(config));

  return { token, ttlSeconds: config.ttlSeconds };
}

const VERIFY_OPTIONS = {
  algorithms: ["HS256"],
  issuer: SESSION_ISSUER,
  audience: SESSION_AUDIENCE,
};

function sidOf(payload: JWTPayload): string | undefined {
  return typeof payload.sid === "string" && payload.sid !== "" ? payload.sid : undefined;
}

export async function readSession(token: string, config: SessionConfig): Promise<SessionPrincipal> {
  const { payload } = await jwtVerify(token, signingKey(config), {
    ...VERIFY_OPTIONS,
    currentDate: config.now ? config.now() : new Date(),
  });

  const subject = typeof payload.sub === "string" ? payload.sub.trim() : "";
  if (!subject) {
    throw new Error("Session is missing its subject");
  }

  // When server sessions are enforced (BFF_ENFORCE_SERVER_SESSION=true), cookies without a sid
  // cannot be refreshed or revoked and are refused once. In best-effort mode (default), a fallback
  // fixed cookie issued while the store was unreachable has no sid and stays valid until its TTL.
  const sid = sidOf(payload);
  if (refreshEnabled(config) && config.enforceServerSession && !sid) {
    throw new Error("Session is missing its session id");
  }

  const principal: SessionPrincipal = {
    subject,
    email: typeof payload.email === "string" ? payload.email : "",
    groups: Array.isArray(payload.groups)
      ? payload.groups.filter((item): item is string => typeof item === "string")
      : [],
    expiresAt: typeof payload.exp === "number" ? new Date(payload.exp * 1000) : new Date(0),
  };
  if (sid) {
    principal.sid = sid;
  }
  return principal;
}

// readSessionIgnoringExpiry checks the signature, issuer, audience and algorithm but not exp. Logout
// uses it to find the session to revoke when the access cookie has already expired. jose verifies the
// signature before it checks any claim, so the payload it attaches to an expiry error is authentic.
export async function readSessionIgnoringExpiry(
  token: string,
  config: SessionConfig,
): Promise<{ subject: string; sid?: string }> {
  let payload: JWTPayload;
  try {
    ({ payload } = await jwtVerify(token, signingKey(config), {
      ...VERIFY_OPTIONS,
      currentDate: config.now ? config.now() : new Date(),
    }));
  } catch (err) {
    if (!(err instanceof errors.JWTExpired)) {
      throw err;
    }
    payload = err.payload;
  }

  const subject = typeof payload.sub === "string" ? payload.sub.trim() : "";
  if (!subject) {
    throw new Error("Session is missing its subject");
  }
  const sid = sidOf(payload);
  return sid ? { subject, sid } : { subject };
}
