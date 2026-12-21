"use client";

import { useCallback, useEffect, useId, useRef, useState, type FocusEvent } from "react";
import { useCurrentUserState } from "@/lib/auth/use-current-user";
import type { DashboardPrincipal } from "./dashboard-shell";

/** Long enough for the pointer to cross the gap between the trigger and the card. */
const CLOSE_DELAY_MS = 150;

export interface UserIdentityDetails {
  email: string;
  username: string;
  roles: string[];
  rolesState: "loading" | "error" | "ready";
  groups: string[];
}

export function buildUserIdentityDetails(
  principal: DashboardPrincipal,
  currentUser: Pick<ReturnType<typeof useCurrentUserState>, "data" | "loading" | "error">,
): UserIdentityDetails {
  const email = principal.email?.trim() || currentUser.data?.email?.trim() || "";
  const username = principal.subject.trim() || currentUser.data?.subject?.trim() || "";
  const groups =
    principal.groups.length > 0 ? principal.groups : (currentUser.data?.groups ?? []);
  const roles = currentUser.data?.roles ?? [];
  const rolesState = currentUser.loading ? "loading" : currentUser.error ? "error" : "ready";

  return { email, username, roles, rolesState, groups };
}

/**
 * The top bar's user identity tag beside Sign out.
 * Hovering, focusing, or clicking opens a detail card with email, username,
 * effective Casbin role(s), and group memberships.
 */
export function UserIdentityBadge({
  principal,
  initialOpen = false,
}: {
  principal: DashboardPrincipal;
  /** Opens the card on first render (intended for tests). */
  initialOpen?: boolean;
}) {
  const currentUser = useCurrentUserState();
  const [open, setOpen] = useState(initialOpen);
  const closeTimer = useRef<number | undefined>(undefined);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const cardId = useId();

  const cancelClose = () => window.clearTimeout(closeTimer.current);
  const show = () => {
    cancelClose();
    if (currentUser.error) {
      currentUser.retry();
    }
    setOpen(true);
  };
  const hide = useCallback(() => {
    window.clearTimeout(closeTimer.current);
    setOpen(false);
  }, []);
  const hideSoon = () => {
    cancelClose();
    if (buttonRef.current?.matches(":focus-visible")) {
      return;
    }
    closeTimer.current = window.setTimeout(() => setOpen(false), CLOSE_DELAY_MS);
  };

  useEffect(() => () => window.clearTimeout(closeTimer.current), []);

  useEffect(() => {
    if (!open) {
      return;
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        hide();
        buttonRef.current?.focus();
      }
    };
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target as Node | null;
      const root = buttonRef.current?.closest(".user-identity");
      if (root && target && !root.contains(target)) {
        hide();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("pointerdown", onPointerDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("pointerdown", onPointerDown);
    };
  }, [open, hide]);

  const onFocus = (event: FocusEvent<HTMLButtonElement>) => {
    if (event.currentTarget.matches(":focus-visible")) {
      show();
    }
  };
  const onBlur = (event: FocusEvent<HTMLDivElement>) => {
    if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
      hide();
    }
  };

  const displayIdentity = principal.email?.trim() || principal.subject;
  const details = open ? buildUserIdentityDetails(principal, currentUser) : null;

  return (
    <div
      className="user-identity"
      onPointerEnter={(event) => event.pointerType === "mouse" && show()}
      onPointerLeave={(event) => event.pointerType === "mouse" && hideSoon()}
      onBlur={onBlur}
    >
      <button
        ref={buttonRef}
        type="button"
        className="user-identity__trigger"
        aria-expanded={open}
        aria-controls={open ? cardId : undefined}
        onFocus={onFocus}
        onClick={() => (open ? hide() : show())}
      >
        <span className="user-identity__label">{displayIdentity}</span>
        <span className="sr-only">, user details</span>
      </button>

      {details ? (
        <div id={cardId} className="user-identity__card" role="region" aria-label="User details">
          <div className="user-identity__header">
            <span className="user-identity__eyebrow">Signed in as</span>
            <div className="user-identity__email">
              {details.email || <span className="user-identity__empty">No email</span>}
            </div>
          </div>

          <dl className="user-identity__rows">
            <div className="user-identity__row">
              <dt>Username</dt>
              <dd className="mono">
                {details.username || <span className="user-identity__empty">Not set</span>}
              </dd>
            </div>

            <div className="user-identity__row">
              <dt>{details.roles.length === 1 ? "Effective role" : "Effective roles"}</dt>
              <dd>
                {details.rolesState === "loading" ? (
                  <span className="user-identity__empty">Loading…</span>
                ) : details.rolesState === "error" ? (
                  <span className="user-identity__error">
                    <span className="user-identity__empty">Unavailable</span>
                    <button
                      type="button"
                      className="user-identity__retry"
                      onClick={currentUser.retry}
                    >
                      Retry
                    </button>
                  </span>
                ) : details.roles.length > 0 ? (
                  <ul className="user-identity__chips">
                    {details.roles.map((role) => (
                      <li key={role} className="user-identity__chip user-identity__chip--role mono">
                        {role}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <span className="user-identity__empty">None assigned</span>
                )}
              </dd>
            </div>

            <div className="user-identity__row">
              <dt>Groups</dt>
              <dd>
                {details.groups.length > 0 ? (
                  <ul className="user-identity__chips user-identity__chips--scroll">
                    {details.groups.map((group) => (
                      <li key={group} className="user-identity__chip mono">
                        {group}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <span className="user-identity__empty">None</span>
                )}
              </dd>
            </div>
          </dl>
        </div>
      ) : null}
    </div>
  );
}
