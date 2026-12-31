"use client";

import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type FocusEvent,
} from "react";
import { AppLink } from "@/components/app-link";
import { TimezoneTimestamp } from "@/components/timezone-timestamp";
import type { ActivityEvent } from "@/lib/api/types";
import {
  DEFAULT_ACTIVITY_FILTERS,
  activityHref,
  filterActivityEvents,
  formatRelativeTime,
  formatUnreadBadge,
  hasActiveActivityFilters,
  isDeletedActivity,
  unreadBadgeTone,
  type ActivityCategoryFilter,
  type ActivityFilterState,
} from "@/lib/views/activity";
import { useActivity } from "./activity-context";
import { useFleetEvents } from "./fleet-events-context";

const CATEGORY_TABS: readonly { value: ActivityCategoryFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "plan", label: "Plans" },
  { value: "exception", label: "Exceptions" },
  { value: "connector", label: "Connectors" },
];

const RELATIVE_TIME_TICK_MS = 30_000;

function BellIcon() {
  return (
    <svg
      className="activity-bell__icon"
      width="17"
      height="17"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9" />
      <path d="M13.73 21a2 2 0 0 1-3.46 0" />
    </svg>
  );
}

function ActivityRowContent({
  ev,
  unread,
  deleted,
  nowMs,
}: {
  ev: ActivityEvent;
  unread: boolean;
  deleted: boolean;
  nowMs: number;
}) {
  const relative = formatRelativeTime(ev.timestamp, nowMs);
  return (
    <>
      <span
        className={`activity-row__dot activity-row__dot--${ev.severity}`}
        aria-hidden="true"
      />
      <div className="activity-row__body">
        <div className={`activity-row__title${unread ? " activity-row__title--unread" : ""}`}>
          {ev.title}
        </div>
        {ev.detail ? <p className="activity-row__detail">{ev.detail}</p> : null}
        <div className="activity-row__meta">
          <span className="activity-row__resource mono">
            {ev.namespace}/{ev.name}
          </span>
          {deleted ? <span className="activity-row__deleted-tag">Deleted</span> : null}
          {ev.actor ? <span className="activity-row__actor">by {ev.actor}</span> : null}
          <span className="activity-row__time">
            {relative ? <span className="activity-row__relative">{relative}</span> : null}
            <span className="activity-row__timestamp">
              <TimezoneTimestamp iso={ev.timestamp} planTimezone="UTC" inline />
            </span>
          </span>
        </div>
      </div>
    </>
  );
}

export interface ActivityBellProps {
  /** Opens the popover on first render (intended for tests). */
  initialOpen?: boolean;
  /** Initial filter selection (intended for tests). */
  initialFilters?: ActivityFilterState;
}

export function ActivityBell({
  initialOpen = false,
  initialFilters = DEFAULT_ACTIVITY_FILTERS,
}: ActivityBellProps) {
  const {
    items,
    loading,
    error,
    retentionCapacity,
    unreadCount,
    highestUnreadSeverity,
    isUnread,
    markRead,
    markAllRead,
    retry,
  } = useActivity();
  const { status: streamStatus } = useFleetEvents();

  const [open, setOpen] = useState(initialOpen);
  const [filters, setFilters] = useState<ActivityFilterState>(initialFilters);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [popoverMaxHeight, setPopoverMaxHeight] = useState<number | null>(null);

  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const popoverId = useId();
  const titleId = useId();

  const close = useCallback((returnFocus = false) => {
    setOpen(false);
    if (returnFocus) {
      triggerRef.current?.focus();
    }
  }, []);

  const handleBlur = (event: FocusEvent<HTMLDivElement>) => {
    if (!open) {
      return;
    }
    const nextTarget = event.relatedTarget;
    if (nextTarget instanceof Node && !rootRef.current?.contains(nextTarget)) {
      close(false);
    }
  };

  useEffect(() => {
    if (!open) {
      return;
    }
    setNowMs(Date.now());
    const timer = window.setInterval(() => setNowMs(Date.now()), RELATIVE_TIME_TICK_MS);

    const updatePopoverMaxHeight = () => {
      const rootRect = rootRef.current?.getBoundingClientRect();
      if (!rootRect) {
        return;
      }
      const topbarRect = rootRef.current?.closest(".topbar")?.getBoundingClientRect();
      const anchorBottom = Math.max(rootRect.bottom, topbarRect?.bottom ?? 0);
      setPopoverMaxHeight(Math.max(220, Math.floor(window.innerHeight - anchorBottom - 16)));
    };
    updatePopoverMaxHeight();

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        close(true);
      }
    };
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target as Node | null;
      if (rootRef.current && target && !rootRef.current.contains(target)) {
        close(false);
      }
    };

    window.addEventListener("resize", updatePopoverMaxHeight);
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("pointerdown", onPointerDown);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("resize", updatePopoverMaxHeight);
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("pointerdown", onPointerDown);
    };
  }, [open, close]);

  const badgeText = formatUnreadBadge(unreadCount);
  const badgeTone = unreadBadgeTone(highestUnreadSeverity);
  const filteredItems = useMemo(
    () => filterActivityEvents(items, filters),
    [items, filters],
  );
  const hasFilters = hasActiveActivityFilters(filters);

  const ariaLabel =
    unreadCount > 0
      ? `Activity notifications, ${unreadCount} unread`
      : "Activity notifications";

  const streamWarning =
    streamStatus === "error"
      ? "Offline: live updates paused"
      : streamStatus === "reconnecting"
        ? "Reconnecting to live stream"
        : null;

  const popoverStyle: CSSProperties | undefined =
    popoverMaxHeight !== null
      ? ({ "--activity-popover-max-height": `${popoverMaxHeight}px` } as CSSProperties)
      : undefined;

  return (
    <div ref={rootRef} className="activity-bell" onBlur={handleBlur}>
      <button
        ref={triggerRef}
        type="button"
        className="activity-bell__trigger"
        aria-label={ariaLabel}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-controls={open ? popoverId : undefined}
        onClick={() => setOpen((prev) => !prev)}
      >
        <BellIcon />
        {badgeText ? (
          <span
            className={`activity-bell__badge activity-bell__badge--${badgeTone} tabular-nums`}
            aria-hidden="true"
          >
            {badgeText}
          </span>
        ) : null}
      </button>

      {open ? (
        <div
          id={popoverId}
          className="activity-popover"
          role="dialog"
          aria-labelledby={titleId}
          style={popoverStyle}
        >
          <div className="activity-popover__header">
            <div className="activity-popover__heading">
              <h2 id={titleId} className="activity-popover__title">
                Recent activity
              </h2>
              {unreadCount > 0 ? (
                <span className="activity-popover__unread-pill tabular-nums">
                  {unreadCount} unread
                </span>
              ) : null}
            </div>
            <button
              type="button"
              className="activity-popover__mark-all"
              onClick={markAllRead}
              disabled={unreadCount === 0}
            >
              Mark all read
            </button>
          </div>

          <div className="activity-popover__filters">
            <div
              className="activity-popover__tabs"
              role="group"
              aria-label="Filter by category"
            >
              {CATEGORY_TABS.map((tab) => {
                const selected = filters.category === tab.value;
                return (
                  <button
                    key={tab.value}
                    type="button"
                    aria-pressed={selected}
                    className={`activity-popover__tab${selected ? " activity-popover__tab--active" : ""}`}
                    onClick={() =>
                      setFilters((prev) => ({ ...prev, category: tab.value }))
                    }
                  >
                    {tab.label}
                  </button>
                );
              })}
            </div>

            <button
              type="button"
              className={`activity-popover__alerts-toggle${filters.alertsOnly ? " activity-popover__alerts-toggle--active" : ""}`}
              aria-pressed={filters.alertsOnly}
              onClick={() =>
                setFilters((prev) => ({ ...prev, alertsOnly: !prev.alertsOnly }))
              }
            >
              Alerts only
            </button>
          </div>

          <div className="activity-popover__body">
            {error && items.length > 0 ? (
              <div className="activity-popover__inline-error" role="alert">
                <span>Could not refresh recent activity.</span>
                <button
                  type="button"
                  className="activity-popover__action-btn"
                  onClick={retry}
                >
                  Retry
                </button>
              </div>
            ) : null}

            {loading && items.length === 0 ? (
              <div className="activity-popover__state" role="status" aria-live="polite">
                <p className="activity-popover__state-title">Loading recent activity...</p>
                <p className="activity-popover__state-copy">
                  Fetching recent plan transitions, exception updates, and connector health changes.
                </p>
              </div>
            ) : error && items.length === 0 ? (
              <div className="activity-popover__state" role="alert">
                <p className="activity-popover__state-title">Could not load recent activity.</p>
                <p className="activity-popover__state-copy">{error.message}</p>
                <button
                  type="button"
                  className="activity-popover__action-btn"
                  onClick={retry}
                >
                  Retry
                </button>
              </div>
            ) : items.length === 0 ? (
              <div className="activity-popover__state">
                <p className="activity-popover__state-title">No recent activity yet.</p>
                <p className="activity-popover__state-copy">
                  Plan transitions, exception changes, and connector health updates will appear here as they happen.
                </p>
              </div>
            ) : filteredItems.length === 0 ? (
              <div className="activity-popover__state">
                <p className="activity-popover__state-title">No activity matches these filters.</p>
                {hasFilters ? (
                  <button
                    type="button"
                    className="activity-popover__action-btn"
                    onClick={() => setFilters(DEFAULT_ACTIVITY_FILTERS)}
                  >
                    Reset filters
                  </button>
                ) : null}
              </div>
            ) : (
              <ul className="activity-list" aria-label="Activity feed">
                {filteredItems.map((ev) => {
                  const unread = isUnread(ev);
                  const deleted = isDeletedActivity(ev);
                  const href = activityHref(ev);
                  const rowClasses = [
                    "activity-row",
                    unread ? "activity-row--unread" : "",
                    unread && ev.severity === "error" ? "activity-row--unread-error" : "",
                  ]
                    .filter(Boolean)
                    .join(" ");

                  return (
                    <li key={ev.id} className={rowClasses}>
                      {href ? (
                        <AppLink
                          href={href}
                          className="activity-row__link"
                          onClick={() => {
                            markRead(ev);
                            close(false);
                          }}
                        >
                          <ActivityRowContent
                            ev={ev}
                            unread={unread}
                            deleted={deleted}
                            nowMs={nowMs}
                          />
                        </AppLink>
                      ) : unread ? (
                        <button
                          type="button"
                          className="activity-row__static activity-row__static--action"
                          aria-label={`Mark read: ${ev.title}`}
                          onClick={() => markRead(ev)}
                        >
                          <ActivityRowContent
                            ev={ev}
                            unread={unread}
                            deleted={deleted}
                            nowMs={nowMs}
                          />
                        </button>
                      ) : (
                        <div className="activity-row__static">
                          <ActivityRowContent
                            ev={ev}
                            unread={unread}
                            deleted={deleted}
                            nowMs={nowMs}
                          />
                        </div>
                      )}
                    </li>
                  );
                })}
              </ul>
            )}
          </div>

          <div className="activity-popover__footer">
            <span>Retention: last {retentionCapacity} fleet events</span>
            {streamWarning ? (
              <span className="activity-popover__stream-warning">{streamWarning}</span>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  );
}
