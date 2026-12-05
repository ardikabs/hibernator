// Development sign-in: lets a developer or a demo skip GitHub/GitLab by choosing
// from a fixed list of users. The BFF still signs a normal session token for the
// chosen user, so hibernator-api verifies it and applies the access policy as
// usual; only the OAuth step is bypassed.
//
// It is off unless BFF_DEV_LOGIN is exactly "true", and the BFF refuses to run
// it in production, because anyone who can reach the page could sign in as any
// listed user.

export interface DevLoginUser {
  subject: string;
  groups: string[];
}

export interface DevLoginConfig {
  users: DevLoginUser[];
}

// provider:name, like the subjects the OAuth providers produce ("github:alice").
const SUBJECT_PATTERN = /^[a-z][a-z0-9-]*:[^\s,=|]+$/;

function parseUser(entry: string): DevLoginUser {
  const eq = entry.indexOf("=");
  const subject = (eq === -1 ? entry : entry.slice(0, eq)).trim();
  if (!SUBJECT_PATTERN.test(subject)) {
    throw new Error(
      `Invalid BFF_DEV_LOGIN_USERS subject ${JSON.stringify(subject)}: expected provider:name, such as github:alice`,
    );
  }
  const groups =
    eq === -1
      ? []
      : entry
          .slice(eq + 1)
          .split("|")
          .map((group) => group.trim())
          .filter(Boolean);
  return { subject, groups };
}

// loadDevLoginConfig returns null when dev login is off. It throws, rather than
// quietly ignoring the setting, when it is asked for in production or is
// misconfigured, so the mistake is seen instead of leaving a sign-in page that
// silently has no way in or, worse, a way in nobody meant to have.
//
// BFF_DEV_LOGIN_USERS is a comma-separated list of "subject" or
// "subject=group|group" entries, for example
// "github:demo-admin,github:alice=team:acme/dev|org:acme".
export function loadDevLoginConfig(env: NodeJS.ProcessEnv = process.env): DevLoginConfig | null {
  if (env.BFF_DEV_LOGIN !== "true") {
    return null;
  }
  if (env.NODE_ENV === "production") {
    throw new Error("BFF_DEV_LOGIN is set, but dev login is disabled in production. Unset BFF_DEV_LOGIN.");
  }

  const entries = (env.BFF_DEV_LOGIN_USERS ?? "")
    .split(",")
    .map((entry) => entry.trim())
    .filter(Boolean);
  if (entries.length === 0) {
    throw new Error("BFF_DEV_LOGIN is true, so BFF_DEV_LOGIN_USERS must list at least one user");
  }

  const users: DevLoginUser[] = [];
  for (const entry of entries) {
    const user = parseUser(entry);
    if (!users.some((existing) => existing.subject === user.subject)) {
      users.push(user);
    }
  }
  return { users };
}

// findDevLoginUser matches the exact configured subject. A sign-in request names
// the user, so it must never be able to ask for one that was not configured.
export function findDevLoginUser(config: DevLoginConfig, subject: string): DevLoginUser | undefined {
  return config.users.find((user) => user.subject === subject);
}
