"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import type { ReactNode } from "react";
import { PRODUCT_NAME } from "@/lib/brand";
import { useFleetEvents, type FleetStreamConnectionState } from "./fleet-events-context";
import { SignOutButton } from "./sign-out-button";
import { ThemeSwitcher } from "./theme-switcher";
import { useTimezonePreference, type TimezoneDisplayMode } from "./timezone-context";

export interface DashboardPrincipal {
  subject: string;
  email?: string;
  groups: string[];
}

export interface DashboardShellProps {
  principal: DashboardPrincipal;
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

function formatStreamStatus(status: FleetStreamConnectionState): {
  label: string;
  modifier: string;
} {
  switch (status) {
    case "connected":
      return { label: "Live", modifier: "stream-indicator--connected" };
    case "reconnecting":
      return { label: "Reconnecting", modifier: "stream-indicator--reconnecting" };
    case "error":
      return { label: "Offline", modifier: "stream-indicator--error" };
    case "connecting":
    default:
      return { label: "Connecting", modifier: "" };
  }
}

export function DashboardShell({ principal, children }: DashboardShellProps) {
  const pathname = usePathname() || "/";
  const { mode, setMode, viewerTimezone } = useTimezonePreference();
  const { status: streamStatus, lastEventAt } = useFleetEvents();

  const streamMeta = formatStreamStatus(streamStatus);
  const displayIdentity = principal.email?.trim() || principal.subject;
  const identityTitle =
    principal.groups.length > 0
      ? `${principal.subject} (${principal.groups.join(", ")})`
      : principal.subject;

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="topbar__inner">
          <div className="topbar__brand-nav">
            <Link href="/" className="brand-mark">
              <span className="brand-mark__accent" aria-hidden="true" />
              <span>{PRODUCT_NAME}</span>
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

            <ThemeSwitcher />

            <span
              className={`stream-indicator${streamMeta.modifier ? ` ${streamMeta.modifier}` : ""}`}
              role="status"
              aria-live="polite"
              title={
                lastEventAt
                  ? `Fleet SSE stream: ${streamMeta.label}. Last event at ${lastEventAt}`
                  : `Fleet SSE stream: ${streamMeta.label}`
              }
            >
              <span className="stream-indicator__dot" aria-hidden="true" />
              <span>{streamMeta.label}</span>
            </span>

            <span className="tag" title={identityTitle}>
              {displayIdentity}
            </span>

            <SignOutButton />
          </div>
        </div>
      </header>

      <main className="page-container">{children}</main>
    </div>
  );
}
