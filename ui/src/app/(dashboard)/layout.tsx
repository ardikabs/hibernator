import { cookies } from "next/headers";
import type { ReactNode } from "react";
import { AppFooter } from "@/components/app-footer";
import { BrandMarkContent } from "@/components/brand-mark";
import { DashboardShell } from "@/components/dashboard-shell";
import { FleetEventsProvider } from "@/components/fleet-events-context";
import { SignInLinks } from "@/components/sign-in-links";
import { TimezoneProvider } from "@/components/timezone-context";
import { TOKEN_COOKIE_NAME } from "@/lib/auth/cookies";
import { PRODUCT_NAME } from "@/lib/brand";
import { loadDevLoginConfig } from "@/lib/auth/dev-login";
import { loadSessionConfig, readSession, type SessionPrincipal } from "@/lib/auth/session";
import { getEnabledProviders, loadOAuthConfigFromEnv } from "@/lib/auth/providers";

export const dynamic = "force-dynamic";

async function readSignedInPrincipal(): Promise<SessionPrincipal | null> {
  const cookieStore = await cookies();
  const token = cookieStore.get(TOKEN_COOKIE_NAME)?.value;
  if (!token) {
    return null;
  }

  try {
    return await readSession(token, loadSessionConfig());
  } catch {
    return null;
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

export default async function DashboardLayout({
  children,
}: Readonly<{
  children: ReactNode;
}>) {
  const principal = await readSignedInPrincipal();

  if (!principal) {
    const providers = getEnabledProviders(loadOAuthConfigFromEnv());
    const devLogin = readDevLogin();

    return (
      <div className="app-shell">
        <header className="topbar">
          <div className="topbar__inner">
            <div className="brand-mark">
              <BrandMarkContent />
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
              <SignInLinks providers={providers} devUsers={devLogin.users} />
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
    <TimezoneProvider>
      <FleetEventsProvider>
        <DashboardShell
          principal={{
            subject: principal.subject,
            email: principal.email,
            groups: principal.groups,
          }}
        >
          {children}
        </DashboardShell>
      </FleetEventsProvider>
    </TimezoneProvider>
  );
}
