import { cookies, headers } from "next/headers";
import { redirect } from "next/navigation";
import type { ReactNode } from "react";
import { AppFooter } from "@/components/app-footer";
import { BasePathProvider } from "@/components/base-path-context";
import { BrandMarkContent } from "@/components/brand-mark";
import { DashboardShell } from "@/components/dashboard-shell";
import { FleetEventsProvider } from "@/components/fleet-events-context";
import { SignInLinks } from "@/components/sign-in-links";
import { TimezoneProvider } from "@/components/timezone-context";
import { SESSION_HINT_COOKIE_NAME, TOKEN_COOKIE_NAME } from "@/lib/auth/cookies";
import { PATH_HEADER, refreshBounceHref } from "@/lib/auth/refresh-client";
import { PRODUCT_NAME } from "@/lib/brand";
import {
  AuthProxyAuthError,
  AuthProxyConfigError,
  AuthProxyUnavailableError,
  resolveAuthProxyVerifier,
  type AuthProxyVerifier,
} from "@/lib/auth/auth-proxy";
import { resolveBasePath } from "@/lib/base-path";
import { ReloadPageButton } from "@/components/sign-out-button";
import { loadDevLoginConfig } from "@/lib/auth/dev-login";
import { loadSessionConfig, readSession, refreshEnabled, type SessionPrincipal } from "@/lib/auth/session";
import { getEnabledProviders, loadOAuthConfigFromEnv } from "@/lib/auth/providers";

export const dynamic = "force-dynamic";

interface SessionState {
  principal: SessionPrincipal | null;
  // Whether the BFF renews sessions (a Valkey address is configured).
  refresh: boolean;
  // Whether a refresh is worth trying: the hint cookie says a refresh token was issued.
  canRefresh: boolean;
}

async function readSessionState(): Promise<SessionState> {
  const cookieStore = await cookies();

  let config: ReturnType<typeof loadSessionConfig>;
  try {
    config = loadSessionConfig();
  } catch {
    return { principal: null, refresh: false, canRefresh: false };
  }
  const refresh = refreshEnabled(config);
  const canRefresh = refresh && Boolean(cookieStore.get(SESSION_HINT_COOKIE_NAME)?.value);

  const token = cookieStore.get(TOKEN_COOKIE_NAME)?.value;
  if (!token) {
    return { principal: null, refresh, canRefresh };
  }
  try {
    return { principal: await readSession(token, config), refresh, canRefresh };
  } catch {
    return { principal: null, refresh, canRefresh };
  }
}

// A misconfigured dev login must show on the sign-in page, not take the whole
// page down, and must never fall back to offering users nobody configured.
function readDevLogin(): { users: string[]; error: string | null } {
  try {
    const config = loadDevLoginConfig();
    return { users: config ? config.users.map((user) => user.subject) : [], error: null };
  } catch (err) {
    return { users: [], error: err instanceof Error ? err.message : "Dev login is misconfigured" };
  }
}

function StatusPage({ basePath, children }: Readonly<{ basePath: string; children: ReactNode }>) {
  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="topbar__inner">
          <div className="brand-mark">
            <BrandMarkContent basePath={basePath} />
          </div>
        </div>
      </header>
      <main className="page-container">{children}</main>
      <AppFooter />
    </div>
  );
}

export default async function DashboardLayout({
  children,
}: Readonly<{
  children: ReactNode;
}>) {
  const requestHeaders = await headers();
  const basePath = resolveBasePath(requestHeaders);

  // Stateless mode: the proxy in front already authenticated the request, so the principal comes from
  // the forwarded token. No cookies, session store, refresh bounce or local sign-in card.
  let verifier: AuthProxyVerifier | null;
  try {
    verifier = resolveAuthProxyVerifier();
  } catch (err) {
    if (!(err instanceof AuthProxyConfigError)) {
      throw err;
    }
    console.error(`hibernator-ui: auth proxy misconfigured (${err.name})`);
    return (
      <StatusPage basePath={basePath}>
        <section className="panel auth-card" aria-label="Auth proxy is misconfigured">
          <div className="banner banner--error" role="alert">
            <strong>Auth proxy is misconfigured</strong>
            <p style={{ margin: "0.35rem 0 0" }}>Check the BFF logs.</p>
          </div>
        </section>
      </StatusPage>
    );
  }
  if (verifier) {
    let verified: Awaited<ReturnType<typeof verifier.verify>>;
    try {
      verified = await verifier.verify(requestHeaders);
    } catch (err) {
      if (err instanceof AuthProxyUnavailableError) {
        return (
          <StatusPage basePath={basePath}>
            <section className="panel auth-card" aria-label="Authentication service unavailable">
              <h1 className="page-title">Authentication service unavailable</h1>
              <p className="page-subtitle" style={{ marginBottom: "1.25rem" }}>
                The console cannot verify your identity right now. Reload the page in a moment.
              </p>
              <ReloadPageButton />
            </section>
          </StatusPage>
        );
      }
      if (!(err instanceof AuthProxyAuthError)) {
        throw err;
      }
      return (
        <StatusPage basePath={basePath}>
          <section className="panel auth-card" aria-label="Session expired">
            <h1 className="page-title">Session expired</h1>
            <p className="page-subtitle" style={{ marginBottom: "1.25rem" }}>
              {err.status === 403
                ? "Your account is not allowed to use this console."
                : "Your session has ended. Reload the page to sign in again."}
            </p>
            <ReloadPageButton />
          </section>
        </StatusPage>
      );
    }
    return (
      <BasePathProvider basePath={basePath} authMode="auth-proxy">
        <TimezoneProvider>
          <FleetEventsProvider>
            <DashboardShell
              principal={{ subject: verified.subject, email: verified.email, groups: verified.groups }}
              session={{ refresh: false, expiresAt: new Date().toISOString() }}
              basePath={basePath}
            >
              {children}
            </DashboardShell>
          </FleetEventsProvider>
        </TimezoneProvider>
      </BasePathProvider>
    );
  }

  const { principal, refresh, canRefresh } = await readSessionState();

  if (!principal) {
    // The access cookie is missing or expired but a refresh token was issued: renew the session
    // and come back to this page. Without the hint (an anonymous visitor, or after a failed
    // refresh cleared it) this falls through to the sign-in card, so the bounce cannot loop.
    if (canRefresh) {
      const path = requestHeaders.get(PATH_HEADER);
      redirect(refreshBounceHref(path, basePath));
    }

    const providers = getEnabledProviders(loadOAuthConfigFromEnv());
    const devLogin = readDevLogin();

    return (
      <div className="app-shell">
        <header className="topbar">
          <div className="topbar__inner">
            <div className="brand-mark">
              <BrandMarkContent basePath={basePath} />
            </div>
          </div>
        </header>
        <main className="page-container">
          <section className="panel auth-card" aria-label={`Sign in to ${PRODUCT_NAME}`}>
            <h1 className="page-title">Sign in</h1>
            <p className="page-subtitle" style={{ marginBottom: "1.25rem" }}>
              Authenticate with your configured identity provider to view fleet hibernation status, schedules, and
              exceptions.
            </p>

            {devLogin.error ? (
              <div className="banner banner--error" role="alert" style={{ marginBottom: "1rem" }}>
                <strong>Dev login is misconfigured</strong>
                <p style={{ margin: "0.35rem 0 0" }}>{devLogin.error}</p>
              </div>
            ) : null}

            {devLogin.users.length > 0 ? (
              <div className="banner banner--warning" role="status" style={{ marginBottom: "1rem" }}>
                <strong>Development sign-in is on</strong>
                <p style={{ margin: "0.35rem 0 0" }}>
                  Anyone who can open this page can sign in as one of the users below. Unset <code>BFF_DEV_LOGIN</code>{" "}
                  outside local development.
                </p>
              </div>
            ) : null}

            {providers.length > 0 || devLogin.users.length > 0 ? (
              <SignInLinks providers={providers} devUsers={devLogin.users} basePath={basePath} />
            ) : (
              <div className="banner banner--warning" role="status">
                <strong>No OAuth2 providers configured</strong>
                <p style={{ margin: "0.35rem 0 0" }}>
                  Set GitHub (<code>GITHUB_CLIENT_ID</code>, <code>GITHUB_CLIENT_SECRET</code>) or GitLab (
                  <code>GITLAB_CLIENT_ID</code>, <code>GITLAB_CLIENT_SECRET</code>) credentials in the BFF environment
                  to enable sign in.
                </p>
              </div>
            )}
          </section>
        </main>
        <AppFooter />
      </div>
    );
  }

  return (
    <BasePathProvider basePath={basePath}>
      <TimezoneProvider>
        <FleetEventsProvider>
          <DashboardShell
            principal={{
              subject: principal.subject,
              email: principal.email,
              groups: principal.groups,
            }}
            session={{ refresh: refresh && Boolean(principal.sid), expiresAt: principal.expiresAt.toISOString() }}
            basePath={basePath}
          >
            {children}
          </DashboardShell>
        </FleetEventsProvider>
      </TimezoneProvider>
    </BasePathProvider>
  );
}
