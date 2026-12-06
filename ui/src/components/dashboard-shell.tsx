"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import type { ReactNode } from "react";
import { SessionKeeper } from "./session-keeper";
import { SignOutButton } from "./sign-out-button";
import { SyncIndicator } from "./sync-indicator";
import { AppFooter } from "./app-footer";
import { BrandMarkContent } from "./brand-mark";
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

export function DashboardShell({ principal, session, children }: DashboardShellProps) {
  const pathname = usePathname() || "/";
  const { mode, setMode, viewerTimezone } = useTimezonePreference();
  const displayIdentity = principal.email?.trim() || principal.subject;
  const identityTitle =
    principal.groups.length > 0
      ? `${principal.subject} (${principal.groups.join(", ")})`
      : principal.subject;

  return (
    <div className="app-shell">
      {session ? <SessionKeeper enabled={session.refresh} expiresAt={session.expiresAt} /> : null}
      <header className="topbar">
        <div className="topbar__inner">
          <div className="topbar__brand-nav">
            <Link href="/" className="brand-mark">
              <BrandMarkContent />
            </Link>

            <nav className="nav-links" aria-label="Primary navigation">
              {NAV_ITEMS.map((item) => {
                const active = item.matches(pathname);
                return (
                  <Link
                    key={item.href}
                    href={item.href}
                    className={`nav-link${active ? " nav-link--active" : ""}`}
                    aria-current={active ? "page" : undefined}
                  >
                    {item.label}
                  </Link>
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

            <span className="tag" title={identityTitle}>
              {displayIdentity}
            </span>

            <SignOutButton />
          </div>
        </div>
      </header>

      <main className="page-container">{children}</main>
      <AppFooter />
    </div>
  );
}
