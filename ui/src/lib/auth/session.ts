import { SignJWT, jwtVerify } from "jose";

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
}

export interface SessionConfig {
  secret: string;
  ttlSeconds: number;
  // For tests.
  now?: () => Date;
}

const DEFAULT_TTL_SECONDS = 900;
const MIN_SESSION_SECRET_LENGTH = 32;

// A session cookie must never be mistaken for an API credential, so it has its own issuer and
// audience, which no token for hibernator-api carries.
const SESSION_ISSUER = "hibernator-ui-session";
const SESSION_AUDIENCE = "hibernator-ui-session";

function parseTtl(raw: string | undefined, name: string): number {
  const value = raw?.trim();
  if (!value) {
    return DEFAULT_TTL_SECONDS;
  }
  const parsed = Number.parseInt(value, 10);
  if (!Number.isFinite(parsed) || parsed <= 0) {
    throw new Error(`Invalid ${name} value: ${value}`);
  }
  return parsed;
}

export function loadSessionConfig(env: Record<string, string | undefined> = process.env): SessionConfig {
  const secret = env.BFF_SESSION_SECRET;
  if (!secret || secret.trim() === "") {
    throw new Error("BFF_SESSION_SECRET is required");
  }
  if (secret.length < MIN_SESSION_SECRET_LENGTH) {
    throw new Error(`BFF_SESSION_SECRET must be at least ${MIN_SESSION_SECRET_LENGTH} characters`);
  }
  return { secret, ttlSeconds: parseTtl(env.BFF_SESSION_TTL_SECONDS, "BFF_SESSION_TTL_SECONDS") };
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
): Promise<{ token: string; ttlSeconds: number }> {
  const subject = identity.subject.trim();
  if (!subject) {
    throw new Error("Cannot issue a session with an empty subject");
  }

  const now = config.now ? config.now() : new Date();
  const iat = Math.floor(now.getTime() / 1000);
  const groups = Array.from(new Set(identity.groups.map((g) => g.trim()).filter(Boolean))).sort();

  const payload: { email?: string; groups: string[] } = { groups };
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

export async function readSession(token: string, config: SessionConfig): Promise<SessionPrincipal> {
  const { payload } = await jwtVerify(token, signingKey(config), {
    algorithms: ["HS256"],
    issuer: SESSION_ISSUER,
    audience: SESSION_AUDIENCE,
    currentDate: config.now ? config.now() : new Date(),
  });

  const subject = typeof payload.sub === "string" ? payload.sub.trim() : "";
  if (!subject) {
    throw new Error("Session is missing its subject");
  }

  return {
    subject,
    email: typeof payload.email === "string" ? payload.email : "",
    groups: Array.isArray(payload.groups)
      ? payload.groups.filter((item): item is string => typeof item === "string")
      : [],
    expiresAt: typeof payload.exp === "number" ? new Date(payload.exp * 1000) : new Date(0),
  };
}
