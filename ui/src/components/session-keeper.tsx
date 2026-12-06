"use client";

import { useEffect } from "react";
import { onRefreshed, refreshSession, type RefreshResult } from "@/lib/auth/refresh-client";

// How long before the access cookie expires to renew it, and how little time left makes a tab that
// just woke up renew at once.
export const REFRESH_LEAD_MS = 60_000;
const RETRY_DELAY_MS = 30_000;
// After this many failed attempts in a row the keeper stops; the next visibilitychange or online
// event tries again. A store that stays down is not hammered by every open tab.
const MAX_CONSECUTIVE_FAILURES = 5;

export interface SessionKeeperController {
  start(): void;
  stop(): void;
  // check refreshes now if less than REFRESH_LEAD_MS remains (or the cookie already expired).
  check(): Promise<void>;
}

export function createSessionKeeper(options: {
  expiresAt: Date;
  refresh?: () => Promise<RefreshResult>;
  subscribe?: (listener: (expiresAt: Date) => void) => () => void;
}): SessionKeeperController {
  const refresh = options.refresh ?? (() => refreshSession());
  const subscribe = options.subscribe ?? onRefreshed;

  let expiresAt = options.expiresAt;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let unsubscribe: (() => void) | null = null;
  let running = false;
  let failures = 0;

  const clear = () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
  };

  const scheduleAt = (delayMs: number) => {
    clear();
    timer = setTimeout(() => {
      timer = null;
      void renew();
    }, Math.max(0, delayMs));
  };

  const scheduleFromExpiry = () => {
    scheduleAt(expiresAt.getTime() - REFRESH_LEAD_MS - Date.now());
  };

  async function renew(): Promise<void> {
    if (!running) {
      return;
    }
    const result = await refresh();
    if (!running) {
      return;
    }
    if (result.ok) {
      failures = 0;
      expiresAt = result.expiresAt;
      scheduleFromExpiry();
      return;
    }
    if (result.reason === "unavailable" && failures + 1 < MAX_CONSECUTIVE_FAILURES) {
      failures += 1;
      scheduleAt(RETRY_DELAY_MS);
      return;
    }
    // Signed out, refresh off, or too many failures: wait for the user to come back.
    failures = result.reason === "unavailable" ? failures + 1 : 0;
    clear();
  }

  return {
    start() {
      if (running) {
        return;
      }
      running = true;
      failures = 0;
      unsubscribe = subscribe((next) => {
        if (!running) {
          return;
        }
        failures = 0;
        expiresAt = next;
        scheduleFromExpiry();
      });
      scheduleFromExpiry();
    },
    stop() {
      running = false;
      clear();
      unsubscribe?.();
      unsubscribe = null;
    },
    async check() {
      if (!running || expiresAt.getTime() - Date.now() >= REFRESH_LEAD_MS) {
        return;
      }
      clear();
      await renew();
    },
  };
}

export interface SessionKeeperProps {
  // False in fixed mode (no Valkey): the component then does nothing at all.
  enabled: boolean;
  // When the access cookie expires, as an ISO time from the layout.
  expiresAt: string;
}

export function SessionKeeper({ enabled, expiresAt }: SessionKeeperProps) {
  useEffect(() => {
    if (!enabled) {
      return;
    }
    const expiry = new Date(expiresAt);
    if (Number.isNaN(expiry.getTime())) {
      return;
    }

    const keeper = createSessionKeeper({ expiresAt: expiry });
    keeper.start();

    const onVisibility = () => {
      if (document.visibilityState === "visible") {
        void keeper.check();
      }
    };
    const onOnline = () => {
      void keeper.check();
    };
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("online", onOnline);

    return () => {
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("online", onOnline);
      keeper.stop();
    };
  }, [enabled, expiresAt]);

  return null;
}
