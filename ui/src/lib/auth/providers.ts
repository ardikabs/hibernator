export type OAuthProvider = "github" | "gitlab";

export interface GitHubOAuthSettings {
  clientId: string;
  clientSecret: string;
  baseUrl: string;
  apiUrl: string;
}

export interface GitLabOAuthSettings {
  clientId: string;
  clientSecret: string;
  baseUrl: string;
}

export interface OAuthConfig {
  github?: GitHubOAuthSettings;
  gitlab?: GitLabOAuthSettings;
}

export interface OAuthIdentity {
  subject: string;
  email: string;
  groups: string[];
}

export type FetchLike = typeof fetch;

const DEFAULT_GITHUB_BASE_URL = "https://github.com";
const DEFAULT_GITHUB_API_URL = "https://api.github.com";
const DEFAULT_GITLAB_BASE_URL = "https://gitlab.com";

function trimTrailingSlash(url: string): string {
  return url.replace(/\/+$/, "");
}

export function isSupportedProvider(value: string): value is OAuthProvider {
  return value === "github" || value === "gitlab";
}

export function loadOAuthConfigFromEnv(env: NodeJS.ProcessEnv = process.env): OAuthConfig {
  const cfg: OAuthConfig = {};

  const ghId = env.GITHUB_CLIENT_ID?.trim();
  const ghSecret = env.GITHUB_CLIENT_SECRET?.trim();
  if (ghId && ghSecret) {
    cfg.github = {
      clientId: ghId,
      clientSecret: ghSecret,
      baseUrl: trimTrailingSlash(env.GITHUB_BASE_URL?.trim() || DEFAULT_GITHUB_BASE_URL),
      apiUrl: trimTrailingSlash(env.GITHUB_API_URL?.trim() || DEFAULT_GITHUB_API_URL),
    };
  }

  const glId = env.GITLAB_CLIENT_ID?.trim();
  const glSecret = env.GITLAB_CLIENT_SECRET?.trim();
  if (glId && glSecret) {
    cfg.gitlab = {
      clientId: glId,
      clientSecret: glSecret,
      baseUrl: trimTrailingSlash(env.GITLAB_BASE_URL?.trim() || DEFAULT_GITLAB_BASE_URL),
    };
  }

  return cfg;
}

export function getEnabledProviders(cfg: OAuthConfig): OAuthProvider[] {
  const enabled: OAuthProvider[] = [];
  if (cfg.github?.clientId && cfg.github?.clientSecret) {
    enabled.push("github");
  }
  if (cfg.gitlab?.clientId && cfg.gitlab?.clientSecret) {
    enabled.push("gitlab");
  }
  return enabled;
}

export function buildAuthorizationUrl(
  provider: OAuthProvider,
  cfg: OAuthConfig,
  state: string,
  callbackUrl: string,
): string {
  if (provider === "github") {
    const gh = cfg.github;
    if (!gh) {
      throw new Error("GitHub OAuth2 provider is not configured");
    }
    const url = new URL(`${gh.baseUrl}/login/oauth/authorize`);
    url.searchParams.set("client_id", gh.clientId);
    url.searchParams.set("redirect_uri", callbackUrl);
    url.searchParams.set("scope", "read:user user:email read:org");
    url.searchParams.set("state", state);
    return url.toString();
  }

  const gl = cfg.gitlab;
  if (!gl) {
    throw new Error("GitLab OAuth2 provider is not configured");
  }
  const url = new URL(`${gl.baseUrl}/oauth/authorize`);
  url.searchParams.set("client_id", gl.clientId);
  url.searchParams.set("redirect_uri", callbackUrl);
  url.searchParams.set("response_type", "code");
  url.searchParams.set("scope", "read_user read_api");
  url.searchParams.set("state", state);
  return url.toString();
}

export async function exchangeCodeForIdentity(
  provider: OAuthProvider,
  cfg: OAuthConfig,
  code: string,
  callbackUrl: string,
  fetchFn: FetchLike = fetch,
): Promise<OAuthIdentity> {
  if (!code.trim()) {
    throw new Error("Authorization code is empty");
  }

  if (provider === "github") {
    const gh = cfg.github;
    if (!gh) {
      throw new Error("GitHub OAuth2 provider is not configured");
    }
    return exchangeGitHubCode(gh, code, callbackUrl, fetchFn);
  }

  const gl = cfg.gitlab;
  if (!gl) {
    throw new Error("GitLab OAuth2 provider is not configured");
  }
  return exchangeGitLabCode(gl, code, callbackUrl, fetchFn);
}

interface GitHubTokenResponse {
  access_token?: string;
  error?: string;
  error_description?: string;
}

interface GitHubUser {
  login?: string;
  email?: string | null;
}

interface GitHubEmail {
  email: string;
  primary: boolean;
  verified: boolean;
}

interface GitHubOrg {
  login: string;
}

interface GitHubTeam {
  slug: string;
  organization?: {
    login?: string;
  };
}

async function exchangeGitHubCode(
  gh: GitHubOAuthSettings,
  code: string,
  callbackUrl: string,
  fetchFn: FetchLike,
): Promise<OAuthIdentity> {
  const tokenResp = await fetchFn(`${gh.baseUrl}/login/oauth/access_token`, {
    method: "POST",
    headers: {
      Accept: "application/json",
      "Content-Type": "application/json",
    },
    body: JSON.stringify({
      client_id: gh.clientId,
      client_secret: gh.clientSecret,
      code,
      redirect_uri: callbackUrl,
    }),
  });

  if (!tokenResp.ok) {
    throw new Error(`GitHub token exchange failed with status ${tokenResp.status}`);
  }

  const tokenData = (await tokenResp.json()) as GitHubTokenResponse;
  if (tokenData.error || !tokenData.access_token) {
    throw new Error(tokenData.error_description || tokenData.error || "GitHub token exchange returned no access_token");
  }

  const accessToken = tokenData.access_token;
  const authHeaders = {
    Authorization: `Bearer ${accessToken}`,
    Accept: "application/vnd.github+json",
    "User-Agent": "hibernator-ui",
  };

  const userResp = await fetchFn(`${gh.apiUrl}/user`, { headers: authHeaders });
  if (!userResp.ok) {
    throw new Error(`GitHub /user failed with status ${userResp.status}`);
  }
  const user = (await userResp.json()) as GitHubUser;
  const login = user.login?.trim();
  if (!login) {
    throw new Error("GitHub /user response missing login");
  }

  let email = user.email?.trim() || "";
  if (!email) {
    const emailsResp = await fetchFn(`${gh.apiUrl}/user/emails`, { headers: authHeaders });
    if (emailsResp.ok) {
      const emails = (await emailsResp.json()) as GitHubEmail[];
      const preferred =
        emails.find((entry) => entry.primary && entry.verified) ??
        emails.find((entry) => entry.verified) ??
        emails.find((entry) => entry.primary) ??
        emails[0];
      email = preferred?.email?.trim() || "";
    }
  }

  const groups: string[] = [];

  const orgsResp = await fetchFn(`${gh.apiUrl}/user/orgs?per_page=100`, { headers: authHeaders });
  if (orgsResp.ok) {
    const orgs = (await orgsResp.json()) as GitHubOrg[];
    for (const org of orgs) {
      if (org.login?.trim()) {
        groups.push(`org:${org.login.trim()}`);
      }
    }
  }

  const teamsResp = await fetchFn(`${gh.apiUrl}/user/teams?per_page=100`, { headers: authHeaders });
  if (teamsResp.ok) {
    const teams = (await teamsResp.json()) as GitHubTeam[];
    for (const team of teams) {
      const orgLogin = team.organization?.login?.trim();
      const slug = team.slug?.trim();
      if (orgLogin && slug) {
        groups.push(`team:${orgLogin}/${slug}`);
      }
    }
  }

  return {
    subject: `github:${login}`,
    email,
    groups: normalizeGroups(groups),
  };
}

interface GitLabTokenResponse {
  access_token?: string;
  error?: string;
  error_description?: string;
}

interface GitLabUser {
  username?: string;
  email?: string;
}

interface GitLabGroup {
  full_path?: string;
}

async function exchangeGitLabCode(
  gl: GitLabOAuthSettings,
  code: string,
  callbackUrl: string,
  fetchFn: FetchLike,
): Promise<OAuthIdentity> {
  const body = new URLSearchParams({
    client_id: gl.clientId,
    client_secret: gl.clientSecret,
    code,
    grant_type: "authorization_code",
    redirect_uri: callbackUrl,
  });

  const tokenResp = await fetchFn(`${gl.baseUrl}/oauth/token`, {
    method: "POST",
    headers: {
      Accept: "application/json",
      "Content-Type": "application/x-www-form-urlencoded",
    },
    body: body.toString(),
  });

  if (!tokenResp.ok) {
    throw new Error(`GitLab token exchange failed with status ${tokenResp.status}`);
  }

  const tokenData = (await tokenResp.json()) as GitLabTokenResponse;
  if (tokenData.error || !tokenData.access_token) {
    throw new Error(tokenData.error_description || tokenData.error || "GitLab token exchange returned no access_token");
  }

  const accessToken = tokenData.access_token;
  const authHeaders = {
    Authorization: `Bearer ${accessToken}`,
    Accept: "application/json",
  };

  const userResp = await fetchFn(`${gl.baseUrl}/api/v4/user`, { headers: authHeaders });
  if (!userResp.ok) {
    throw new Error(`GitLab /api/v4/user failed with status ${userResp.status}`);
  }
  const user = (await userResp.json()) as GitLabUser;
  const username = user.username?.trim();
  if (!username) {
    throw new Error("GitLab /api/v4/user response missing username");
  }

  const groups: string[] = [];
  const groupsResp = await fetchFn(`${gl.baseUrl}/api/v4/groups?min_access_level=10&per_page=100`, {
    headers: authHeaders,
  });
  if (groupsResp.ok) {
    const glGroups = (await groupsResp.json()) as GitLabGroup[];
    for (const grp of glGroups) {
      if (grp.full_path?.trim()) {
        groups.push(`group:${grp.full_path.trim()}`);
      }
    }
  }

  return {
    subject: `gitlab:${username}`,
    email: user.email?.trim() || "",
    groups: normalizeGroups(groups),
  };
}

function normalizeGroups(groups: string[]): string[] {
  return Array.from(new Set(groups.map((g) => g.trim()).filter(Boolean))).sort();
}
