"use client";

import { useEffect, useRef, type FocusEvent } from "react";
import { AppLink } from "@/components/app-link";
import type { ActivityEvent } from "@/lib/api/types";
import { ACTIVITY_WARNING_TOAST_MS, activityHref } from "@/lib/views/activity";
import { useActivity } from "./activity-context";

export interface PausableTimer {
  pause: () => void;
  resume: () => void;
  clear: () => void;
}

export function createPausableTimer(
  onComplete: () => void,
  durationMs: number,
  now: () => number = () => Date.now(),
): PausableTimer {
  let remaining = Math.max(0, durationMs);
  let startedAt: number | null = null;
  let handle: ReturnType<typeof setTimeout> | null = null;
  let cleared = false;

  const start = () => {
    if (cleared || handle !== null) {
      return;
    }
    startedAt = now();
    handle = setTimeout(() => {
      handle = null;
      startedAt = null;
      remaining = 0;
      if (!cleared) {
        cleared = true;
        onComplete();
      }
    }, remaining);
  };

  start();

  return {
    pause() {
      if (cleared || handle === null) {
        return;
      }
      clearTimeout(handle);
      handle = null;
      if (startedAt !== null) {
        remaining = Math.max(0, remaining - (now() - startedAt));
        startedAt = null;
      }
    },
    resume() {
      if (cleared || handle !== null) {
        return;
      }
      start();
    },
    clear() {
      cleared = true;
      if (handle !== null) {
        clearTimeout(handle);
        handle = null;
      }
      startedAt = null;
    },
  };
}

function CloseIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      aria-hidden="true"
    >
      <path d="M4 4l8 8M12 4l-8 8" />
    </svg>
  );
}

function ActivityToastItem({
  toast,
  onMarkRead,
  onDismiss,
}: {
  toast: ActivityEvent;
  onMarkRead: (ev: ActivityEvent) => void;
  onDismiss: (id: string) => void;
}) {
  const timerRef = useRef<PausableTimer | null>(null);
  const pointerInsideRef = useRef(false);
  const focusInsideRef = useRef(false);
  const href = activityHref(toast);
  const isError = toast.severity === "error";

  useEffect(() => {
    if (isError) {
      return;
    }
    const timer = createPausableTimer(
      () => onDismiss(toast.id),
      ACTIVITY_WARNING_TOAST_MS,
    );
    timerRef.current = timer;
    return () => {
      timer.clear();
      timerRef.current = null;
    };
  }, [isError, toast.id, onDismiss]);

  const syncPause = () => {
    if (pointerInsideRef.current || focusInsideRef.current) {
      timerRef.current?.pause();
    } else {
      timerRef.current?.resume();
    }
  };

  const handlePointerEnter = () => {
    pointerInsideRef.current = true;
    syncPause();
  };

  const handlePointerLeave = () => {
    pointerInsideRef.current = false;
    syncPause();
  };

  const handleFocusCapture = () => {
    focusInsideRef.current = true;
    syncPause();
  };

  const handleBlurCapture = (event: FocusEvent<HTMLDivElement>) => {
    if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
      focusInsideRef.current = false;
      syncPause();
    }
  };

  return (
    <div
      className={`activity-toast activity-toast--${isError ? "error" : "warning"}`}
      role={isError ? "alert" : "status"}
      onPointerEnter={handlePointerEnter}
      onPointerLeave={handlePointerLeave}
      onFocusCapture={handleFocusCapture}
      onBlurCapture={handleBlurCapture}
    >
      <div className="activity-toast__head">
        <div className="activity-toast__eyebrow">
          <span
            className={`activity-toast__dot activity-toast__dot--${isError ? "error" : "warning"}`}
            aria-hidden="true"
          />
          <span className="activity-toast__severity">
            {isError ? "Error" : "Warning"}
          </span>
          <span className="activity-toast__resource mono">
            {toast.namespace}/{toast.name}
          </span>
        </div>

        <button
          type="button"
          className="activity-toast__dismiss"
          aria-label={`Dismiss alert: ${toast.title}`}
          onClick={() => onDismiss(toast.id)}
        >
          <CloseIcon />
        </button>
      </div>

      <div className="activity-toast__title">{toast.title}</div>
      {toast.detail ? <p className="activity-toast__detail">{toast.detail}</p> : null}

      <div className="activity-toast__actions">
        {href ? (
          <AppLink
            href={href}
            className="activity-toast__view"
            onClick={() => {
              onMarkRead(toast);
              onDismiss(toast.id);
            }}
          >
            View
          </AppLink>
        ) : null}
        <button
          type="button"
          className="activity-toast__dismiss-text"
          onClick={() => onDismiss(toast.id)}
        >
          Dismiss
        </button>
      </div>
    </div>
  );
}

export function ActivityToasts() {
  const { toasts, markRead, dismissToast } = useActivity();

  return (
    <div
      className="activity-toasts"
      role="region"
      aria-label="Critical activity alerts"
      aria-live="polite"
      aria-relevant="additions"
    >
      {toasts.map((toast) => (
        <ActivityToastItem
          key={toast.id}
          toast={toast}
          onMarkRead={markRead}
          onDismiss={dismissToast}
        />
      ))}
    </div>
  );
}
