"use client";

import { AppLink } from "@/components/app-link";
import { usePathname } from "next/navigation";
import { useEffect, type ReactNode } from "react";
import { SessionKeeper } from "./session-keeper";
import { SignOutButton } from "./sign-out-button";
import { SyncIndicator } from "./sync-indicator";
import { UserIdentityBadge } from "./user-identity-badge";
import { AppFooter } from "./app-footer";
import { ActivityBell } from "./activity-bell";
import { ActivityProvider } from "./activity-context";
import { ActivityToasts } from "./activity-toasts";
import { BrandMarkContent } from "./brand-mark";
import { stripBasePath } from "@/lib/base-path";
import { syncCurrentUserSubject, useCurrentUser } from "@/lib/auth/use-current-user";
import { canReadAudit } from "@/lib/views/audit";
import { useTimezonePreference, type TimezoneDisplayMode } from "./timezone-context";

export interface DashboardPrincipal {
  subject: string;
  email?: string;
  groups: string[];
}

export interface DashboardSession {
  // True when the BFF renews sessions; false leaves the session exactly as it was.
  refresh: boolean;
  // When the access cookie expires, as an ISO time.
  expiresAt: string;
}

export interface DashboardShellProps {
  principal: DashboardPrincipal;
  session?: DashboardSession;
  basePath?: string;
  children: ReactNode;
}

interface NavItem {
  href: string;
  label: string;
  matches: (pathname: string) => boolean;
}

const NAV_ITEMS: readonly NavItem[] = [
  {
    href: "/",
    label: "Status Board",
    matches: (pathname) => pathname === "/" || pathname.startsWith("/plans"),
  },
  {
    href: "/connectors",
    label: "Connectors",
    matches: (pathname) => pathname === "/connectors" || pathname.startsWith("/connectors/"),
  },
  {
    href: "/timeline",
    label: "Timeline",
    matches: (pathname) => pathname === "/timeline" || pathname.startsWith("/timeline/"),
  },
  {
    href: "/upcoming",
    label: "Upcoming",
    matches: (pathname) => pathname === "/upcoming" || pathname.startsWith("/upcoming/"),
  },
  {
    href: "/exceptions",
    label: "Exceptions",
    matches: (pathname) => pathname === "/exceptions" || pathname.startsWith("/exceptions/"),
  },
];

const AUDIT_NAV_ITEM: NavItem = {
  href: "/audit",
  label: "Audit Trail",
  matches: (pathname) => pathname === "/audit" || pathname.startsWith("/audit/"),
};

export function DashboardShell({ principal, session, basePath = "", children }: DashboardShellProps) {
  // Set during render, before any child effect issues a request; both setters are idempotent.
  const pathname = stripBasePath(usePathname() || "/", basePath);
  const { mode, setMode, viewerTimezone } = useTimezonePreference();
  const me = useCurrentUser();

  useEffect(() => {
    syncCurrentUserSubject(principal.subject);
  }, [principal.subject]);

  const effectiveMe = me && me.subject === principal.subject ? me : null;
  const navItems = canReadAudit(effectiveMe) ? [...NAV_ITEMS, AUDIT_NAV_ITEM] : NAV_ITEMS;

  return (
    <ActivityProvider subject={principal.subject}>
      <div className="app-shell">
        {session ? <SessionKeeper enabled={session.refresh} expiresAt={session.expiresAt} /> : null}
        <header className="topbar">
          <div className="topbar__inner">
            <div className="topbar__brand-nav">
              <AppLink href="/" className="brand-mark">
                <BrandMarkContent basePath={basePath} />
              </AppLink>

              <nav className="nav-links" aria-label="Primary navigation">
                {navItems.map((item) => {
                  const active = item.matches(pathname);
                  return (
                    <AppLink
                      key={item.href}
                      href={item.href}
                      className={`nav-link${active ? " nav-link--active" : ""}`}
                      aria-current={active ? "page" : undefined}
                    >
                      {item.label}
                    </AppLink>
                  );
                })}
              </nav>
            </div>

            <div className="topbar__controls">
              <label className="tz-switcher" htmlFor="global-tz-mode">
                <span>Time</span>
                <select
                  id="global-tz-mode"
                  className="select"
                  value={mode}
                  onChange={(event) => setMode(event.target.value as TimezoneDisplayMode)}
                  title={`Local browser timezone: ${viewerTimezone}`}
                >
                  <option value="both">Both (Plan + Local)</option>
                  <option value="plan">Plan timezone</option>
                  <option value="viewer">Local timezone</option>
                </select>
              </label>

              <SyncIndicator />

              <ActivityBell />

              <UserIdentityBadge principal={principal} />

              <SignOutButton />
            </div>
          </div>
        </header>

        <main className="page-container">{children}</main>
        <AppFooter />
        <ActivityToasts />
      </div>
    </ActivityProvider>
  );
}
