"use client";

import { useCallback, useEffect, useId, useRef, useState, type FocusEvent } from "react";
import { useFleetEvents } from "./fleet-events-context";
import { describeSyncBadge, describeSyncDetails } from "@/lib/views/sync-status";

const TIME_FORMAT = new Intl.DateTimeFormat(undefined, {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hourCycle: "h23",
});

const formatTime = (ms: number) => TIME_FORMAT.format(ms);

/** Long enough for the pointer to cross the gap between the badge and the popover. */
const CLOSE_DELAY_MS = 150;

/**
 * The top bar's sync badge: one word for the connection ("Live", "Reconnecting…", "Offline").
 * Hovering, focusing or tapping it opens a popover with when the console last synced and when it
 * next will. Only the connection state is announced; the countdown ticks only while the popover
 * is open, so the top bar doesn't re-render every second.
 */
export function SyncIndicator() {
  const { status, sync, controllerVersion } = useFleetEvents();
  const badge = describeSyncBadge(status);
  const [open, setOpen] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const closeTimer = useRef<number | undefined>(undefined);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const popoverId = useId();

  const cancelClose = () => window.clearTimeout(closeTimer.current);
  const show = () => {
    cancelClose();
    setOpen(true);
  };
  const hide = useCallback(() => {
    window.clearTimeout(closeTimer.current);
    setOpen(false);
  }, []);
  const hideSoon = () => {
    cancelClose();
    // Keep it open while a keyboard user is on the badge; the pointer leaving doesn't close it then.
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
    setNowMs(Date.now());
    const timer = window.setInterval(() => setNowMs(Date.now()), 1000);
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        hide();
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open, hide]);

  const onFocus = (event: FocusEvent<HTMLButtonElement>) => {
    // A mouse click also focuses the button; only keyboard focus opens it here (clicks open it below).
    if (event.currentTarget.matches(":focus-visible")) {
      show();
    }
  };
  const onBlur = (event: FocusEvent<HTMLDivElement>) => {
    if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
      hide();
    }
  };

  const details = open
    ? describeSyncDetails(
        {
          status,
          controllerVersion,
          lastSyncMs: sync?.lastSyncMs,
          nextSyncMs: sync?.nextSyncMs,
          intervalMs: sync?.intervalMs,
          nowMs,
        },
        formatTime,
      )
    : null;

  return (
    <div
      className={`sync-indicator sync-indicator--${badge.tone}`}
      onPointerEnter={(event) => event.pointerType === "mouse" && show()}
      onPointerLeave={(event) => event.pointerType === "mouse" && hideSoon()}
      onBlur={onBlur}
    >
      <button
        ref={buttonRef}
        type="button"
        className="sync-indicator__badge"
        aria-expanded={open}
        aria-controls={open ? popoverId : undefined}
        onFocus={onFocus}
        onClick={show}
      >
        <span className="sync-indicator__dot" aria-hidden="true" />
        <span>{badge.label}</span>
        <span className="sr-only">, sync details</span>
      </button>
      <span className="sr-only" role="status">
        {badge.announcement}
      </span>
      {details ? (
        <div id={popoverId} className="sync-indicator__popover" role="group" aria-label="Sync details">
          <dl className="sync-indicator__rows">
            {details.rows.map((row) => (
              <div key={row.term} className="sync-indicator__row">
                <dt>{row.term}</dt>
                <dd>{row.value}</dd>
              </div>
            ))}
          </dl>
          <p className="sync-indicator__note">{details.note}</p>
        </div>
      ) : null}
    </div>
  );
}
