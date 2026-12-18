import { createRemoteJWKSet, errors, jwtVerify, type JWTVerifyGetKey } from "jose";

export interface AuthProxyConfig {
  jwksUrl: string;
  issuer: string;
  audience: string;
  logoutUrl: string;
}

export interface VerifiedPrincipal {
  subject: string;
  email: string;
  groups: string[];
}

export class AuthProxyConfigError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "AuthProxyConfigError";
  }
}

export class AuthProxyAuthError extends Error {
  readonly status: 401 | 403;
  constructor(status: 401 | 403, message: string) {
    super(message);
    this.name = "AuthProxyAuthError";
    this.status = status;
  }
}

export class AuthProxyUnavailableError extends Error {
  readonly status = 503 as const;
  constructor() {
    super("authentication service unavailable");
    this.name = "AuthProxyUnavailableError";
  }
}

export interface AuthProxyVerifier {
  verify(headers: Headers): Promise<VerifiedPrincipal>;
}

export interface AuthProxyVerifierOptions {
  getKey?: JWTVerifyGetKey;
  now?: () => Date | number;
  jwksCooldownMs?: number;
}

const ALGORITHMS = ["RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "PS256", "PS384", "PS512", "EdDSA"];
const CLOCK_TOLERANCE_SECONDS = 5;
const JWKS_COOLDOWN_MS = 10_000;
const JWKS_CACHE_MAX_AGE_MS = 10 * 60_000;
const JWKS_TIMEOUT_MS = 5_000;

// Header values must be printable ASCII; limits mirror proxy/upstream-auth.ts.
const HEADER_SAFE = /^[\x20-\x7e]+$/;
export const MAX_SUBJECT = 256;
export const MAX_EMAIL = 320;
export const MAX_GROUP = 256;
export const MAX_GROUPS = 200;

export function headerSafe(value: string, max: number): boolean {
  return value.length <= max && HEADER_SAFE.test(value);
}

export function authProxyEnabled(env: NodeJS.ProcessEnv = process.env): boolean {
  const raw = env.AUTH_PROXY_ENABLED?.trim().toLowerCase();
  return !!raw && raw !== "false";
}

function requireEnv(env: NodeJS.ProcessEnv, name: string): string {
  const value = env[name]?.trim();
  if (!value) {
    throw new AuthProxyConfigError(`${name} is required when AUTH_PROXY_ENABLED=true`);
  }
  return value;
}

function parseHttpUrl(name: string, value: string): string {
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    throw new AuthProxyConfigError(`${name} must be an absolute http(s) URL`);
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new AuthProxyConfigError(`${name} must be an absolute http(s) URL`);
  }
  return value;
}

let legacyWarned = false;

function warnLegacyProviders(env: NodeJS.ProcessEnv): void {
  if (legacyWarned) {
    return;
  }
  const github = env.GITHUB_CLIENT_ID?.trim() || env.GITHUB_CLIENT_SECRET?.trim();
  const gitlab = env.GITLAB_CLIENT_ID?.trim() || env.GITLAB_CLIENT_SECRET?.trim();
  if (github || gitlab) {
    legacyWarned = true;
    console.warn(
      "AUTH_PROXY_ENABLED=true: GITHUB_*/GITLAB_* OAuth settings are ignored; auth-proxy mode takes precedence",
    );
  }
}

export function loadAuthProxyConfig(env: NodeJS.ProcessEnv = process.env): AuthProxyConfig | null {
  if (!authProxyEnabled(env)) {
    return null;
  }
  if (env.AUTH_PROXY_ENABLED?.trim().toLowerCase() !== "true") {
    throw new AuthProxyConfigError('AUTH_PROXY_ENABLED must be "true" or "false"');
  }
  const jwksUrl = parseHttpUrl("AUTH_PROXY_JWKS_URL", requireEnv(env, "AUTH_PROXY_JWKS_URL"));
  const issuer = requireEnv(env, "AUTH_PROXY_JWT_ISSUER");
  const audience = requireEnv(env, "AUTH_PROXY_JWT_AUDIENCE");
  const logoutUrl = parseHttpUrl("AUTH_PROXY_LOGOUT_URL", requireEnv(env, "AUTH_PROXY_LOGOUT_URL"));
  warnLegacyProviders(env);
  return { jwksUrl, issuer, audience, logoutUrl };
}

function extractBearer(headers: Headers): string {
  const raw = headers.get("authorization");
  if (!raw) {
    throw new AuthProxyAuthError(401, "missing bearer token");
  }
  const match = /^Bearer +([^\s]+)$/i.exec(raw.trim());
  if (!match) {
    throw new AuthProxyAuthError(401, "malformed authorization header");
  }
  return match[1];
}

// A validly signed token that lacks usable identity is a 403; anything that fails
// cryptographic or claim validation is a 401.
const GROUPS_WARN_INTERVAL_MS = 60_000;
let groupsWarnedAt = 0;

function filterGroups(raw: string[]): string[] {
  const usable = raw.filter((g) => g !== "" && headerSafe(g, MAX_GROUP));
  const groups = usable.slice(0, MAX_GROUPS);
  const dropped = raw.length - groups.length;
  const now = Date.now();
  if (dropped > 0 && (groupsWarnedAt === 0 || now - groupsWarnedAt >= GROUPS_WARN_INTERVAL_MS)) {
    groupsWarnedAt = now;
    console.warn(`auth-proxy: dropped ${dropped} of ${raw.length} unusable groups from the token`);
  }
  return groups;
}

function extractPrincipal(claims: Record<string, unknown>): VerifiedPrincipal {
  const rawSubject = claims.preferred_username;
  const subject = typeof rawSubject === "string" ? rawSubject.trim() : "";
  if (!subject || !headerSafe(subject, MAX_SUBJECT)) {
    throw new AuthProxyAuthError(403, "token has no usable preferred_username claim");
  }
  const rawEmail = claims.email;
  const email = typeof rawEmail === "string" ? rawEmail.trim() : "";
  if (!email || !headerSafe(email, MAX_EMAIL)) {
    throw new AuthProxyAuthError(403, "token has no usable email claim");
  }
  const rawGroups = claims.groups;
  let groups: string[] = [];
  if (rawGroups !== undefined && rawGroups !== null) {
    if (!Array.isArray(rawGroups) || !rawGroups.every((g) => typeof g === "string")) {
      throw new AuthProxyAuthError(403, "token has an invalid groups claim");
    }
    groups = filterGroups(rawGroups as string[]);
  }
  return { subject, email, groups };
}

// Only token-validation failures mean "invalid token". Anything else out of jwtVerify comes from
// retrieving the JWKS (timeout, network error, non-200, unparsable or malformed key set) and must
// not look like a bad credential.
function isTokenFailure(err: unknown): boolean {
  return (
    err instanceof errors.JWTInvalid ||
    err instanceof errors.JWTExpired ||
    err instanceof errors.JWTClaimValidationFailed ||
    err instanceof errors.JWSInvalid ||
    err instanceof errors.JWSSignatureVerificationFailed ||
    err instanceof errors.JOSEAlgNotAllowed ||
    err instanceof errors.JOSENotSupported ||
    err instanceof errors.JWKSNoMatchingKey ||
    err instanceof errors.JWKSMultipleMatchingKeys ||
    err instanceof errors.JWKInvalid
  );
}

export function createAuthProxyVerifier(config: AuthProxyConfig, opts: AuthProxyVerifierOptions = {}): AuthProxyVerifier {
  const getKey: JWTVerifyGetKey =
    opts.getKey ??
    createRemoteJWKSet(new URL(config.jwksUrl), {
      cooldownDuration: opts.jwksCooldownMs ?? JWKS_COOLDOWN_MS,
      cacheMaxAge: JWKS_CACHE_MAX_AGE_MS,
      timeoutDuration: JWKS_TIMEOUT_MS,
    });

  return {
    async verify(headers: Headers): Promise<VerifiedPrincipal> {
      const token = extractBearer(headers);
      let claims: Record<string, unknown>;
      try {
        const result = await jwtVerify(token, getKey, {
          issuer: config.issuer,
          audience: config.audience,
          algorithms: ALGORITHMS,
          requiredClaims: ["exp"],
          clockTolerance: CLOCK_TOLERANCE_SECONDS,
          ...(opts.now ? { currentDate: new Date(opts.now()) } : {}),
        });
        claims = result.payload as Record<string, unknown>;
      } catch (err) {
        if (isTokenFailure(err)) {
          throw new AuthProxyAuthError(401, "invalid bearer token");
        }
        throw new AuthProxyUnavailableError();
      }
      return extractPrincipal(claims);
    },
  };
}

let shared: { key: string; verifier: AuthProxyVerifier } | undefined;

export function resolveAuthProxyVerifier(env: NodeJS.ProcessEnv = process.env): AuthProxyVerifier | null {
  const config = loadAuthProxyConfig(env);
  if (!config) {
    return null;
  }
  const key = JSON.stringify(config);
  if (!shared || shared.key !== key) {
    shared = { key, verifier: createAuthProxyVerifier(config) };
  }
  return shared.verifier;
}
