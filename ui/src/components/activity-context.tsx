"use client";

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type ActivityEvent,
  type ActivityQueryParams,
  type ActivityResponse,
  type ActivitySeverity,
  type FleetStreamEvent,
  type ParsedApiError,
} from "@/lib/api/types";
import { isReconnectFleetEvent } from "@/lib/hooks/use-chunked-pagination";
import {
  ACTIVITY_MAX_ITEMS,
  ACTIVITY_MAX_TOASTS,
  countUnread,
  enqueueToast,
  highestUnreadSeverity as computeHighestUnreadSeverity,
  isActivityUnread,
  latestActivityTimestamp,
  markAllReadInWatermark,
  markEventReadInWatermark,
  mergeActivityEvents,
  parseWatermark,
  readWatermark,
  shouldSpawnToast,
  watermarkStorageKey,
  writeWatermark,
  type ActivityWatermark,
  type StorageLike,
} from "@/lib/views/activity";
import { useFleetEvents } from "./fleet-events-context";

const DEFAULT_RETENTION_CAPACITY = 200;
const INITIAL_FETCH_LIMIT = 100;

export type ActivityFetchOutcome =
  | { ok: true; data: ActivityResponse }
  | { ok: false; error: ParsedApiError };

export type ActivityFetcher = (
  params: ActivityQueryParams,
  signal: AbortSignal,
) => Promise<ActivityFetchOutcome>;

export interface ActivityControllerState {
  items: ActivityEvent[];
  loading: boolean;
  error: ParsedApiError | null;
  retentionCapacity: number;
  watermark: ActivityWatermark | null;
  toasts: ActivityEvent[];
}

export interface ActivityControllerOptions {
  subject: string;
  fetcher: ActivityFetcher;
  storage?: StorageLike | null;
  now?: () => string;
}

export interface ActivityController {
  getState: () => ActivityControllerState;
  subscribe: (listener: () => void) => () => void;
  init: () => Promise<void>;
  retry: () => Promise<void>;
  handleLiveEvent: (ev: ActivityEvent) => void;
  handleReconnect: () => Promise<void>;
  handleStorageEvent: (key: string | null, newValue: string | null) => void;
  markRead: (ev: ActivityEvent) => void;
  markAllRead: () => void;
  dismissToast: (id: string) => void;
  dispose: () => void;
}

export function isReconnectReloadEvent(event: FleetStreamEvent | null): boolean {
  if (!event) {
    return false;
  }
  return isReconnectFleetEvent(event) || (event as { type?: string }).type === "reload";
}

export function createActivityController({
  subject,
  fetcher,
  storage,
  now = () => new Date().toISOString(),
}: ActivityControllerOptions): ActivityController {
  const listeners = new Set<() => void>();
  const seenToastIds = new Set<string>();
  const pendingReadEvents: ActivityEvent[] = [];
  let active = true;
  let loaded = false;
  let earliestEarlyLiveMs: number | null = null;
  let lastServerTimestamp: string | null = null;
  let initialAbort: AbortController | null = null;
  let reconnectAbort: AbortController | null = null;

  let state: ActivityControllerState = {
    items: [],
    loading: true,
    error: null,
    retentionCapacity: DEFAULT_RETENTION_CAPACITY,
    watermark: null,
    toasts: [],
  };

  const emit = () => {
    for (const listener of listeners) {
      listener();
    }
  };

  const setState = (next: ActivityControllerState) => {
    state = next;
    emit();
  };

  const recordServerTimestamp = (iso: string | null | undefined) => {
    if (!iso) {
      return;
    }
    const ms = Date.parse(iso);
    if (Number.isNaN(ms)) {
      return;
    }
    const currentMs = lastServerTimestamp ? Date.parse(lastServerTimestamp) : -Infinity;
    if (ms > currentMs) {
      lastServerTimestamp = iso;
    }
  };

  const ensureWatermark = (fallbackIso: string): ActivityWatermark => {
    const existing = state.watermark ?? readWatermark(subject, storage);
    if (existing) {
      return existing;
    }
    const created: ActivityWatermark = {
      lastReadAt: fallbackIso,
      readIds: [],
    };
    writeWatermark(subject, created, storage);
    return created;
  };

  const loadInitial = async () => {
    if (!active) {
      return;
    }
    initialAbort?.abort();
    reconnectAbort?.abort();
    const controller = new AbortController();
    initialAbort = controller;

    setState({
      ...state,
      loading: true,
      error: null,
    });

    let outcome: ActivityFetchOutcome;
    try {
      outcome = await fetcher({ limit: INITIAL_FETCH_LIMIT }, controller.signal);
    } catch {
      if (!active || controller.signal.aborted) {
        return;
      }
      outcome = {
        ok: false,
        error: {
          status: 0,
          code: "network_error",
          message: "Unable to load recent activity. Check connectivity and retry.",
        },
      };
    } finally {
      if (initialAbort === controller) {
        initialAbort = null;
      }
    }

    if (!active || controller.signal.aborted) {
      return;
    }

    if (!outcome.ok) {
      setState({
        ...state,
        loading: false,
        error: outcome.error,
      });
      return;
    }

    loaded = true;
    const response = outcome.data;
    recordServerTimestamp(response.generatedAt);
    recordServerTimestamp(latestActivityTimestamp(response.items));

    const stored = readWatermark(subject, storage);
    let nextWatermark = stored ?? state.watermark;
    let watermarkChanged = false;
    if (!nextWatermark) {
      // First visit: anchor lastReadAt in the server clock domain so historical items stay
      // read while preserving any live SSE events that arrived before loadInitial resolved.
      const generatedMs = response.generatedAt ? Date.parse(response.generatedAt) : Number.NaN;
      let anchorIso: string;
      if (earliestEarlyLiveMs !== null) {
        const beforeEarlyMs = earliestEarlyLiveMs - 1;
        const anchorMs = !Number.isNaN(generatedMs)
          ? Math.min(generatedMs, beforeEarlyMs)
          : beforeEarlyMs;
        anchorIso = new Date(anchorMs).toISOString();
      } else if (response.generatedAt && !Number.isNaN(generatedMs)) {
        anchorIso = response.generatedAt;
      } else {
        anchorIso = latestActivityTimestamp(response.items) ?? now();
      }
      nextWatermark = {
        lastReadAt: anchorIso,
        readIds: [],
      };
      watermarkChanged = true;
    }

    earliestEarlyLiveMs = null;

    if (pendingReadEvents.length > 0) {
      for (const pendingEv of pendingReadEvents) {
        const updated = markEventReadInWatermark(nextWatermark, pendingEv);
        if (updated !== nextWatermark) {
          nextWatermark = updated;
          watermarkChanged = true;
        }
      }
      pendingReadEvents.length = 0;
    }

    if (watermarkChanged) {
      writeWatermark(subject, nextWatermark, storage);
    }

    const capacity =
      typeof response.retentionCapacity === "number" && response.retentionCapacity > 0
        ? response.retentionCapacity
        : DEFAULT_RETENTION_CAPACITY;

    setState({
      ...state,
      items: mergeActivityEvents(state.items, response.items, ACTIVITY_MAX_ITEMS),
      loading: false,
      error: null,
      retentionCapacity: capacity,
      watermark: nextWatermark,
    });
  };

  const init = async () => {
    active = true;
    if (loaded || (initialAbort !== null && !initialAbort.signal.aborted)) {
      return;
    }
    await loadInitial();
  };

  const retry = async () => {
    active = true;
    await loadInitial();
  };

  const handleLiveEvent = (ev: ActivityEvent) => {
    if (!active || !ev.id) {
      return;
    }
    recordServerTimestamp(ev.timestamp);
    if (!loaded) {
      const evMs = Date.parse(ev.timestamp);
      if (!Number.isNaN(evMs)) {
        earliestEarlyLiveMs =
          earliestEarlyLiveMs === null ? evMs : Math.min(earliestEarlyLiveMs, evMs);
      }
    }
    const nextItems = mergeActivityEvents(state.items, [ev], ACTIVITY_MAX_ITEMS);
    let nextWatermark = state.watermark;
    if (loaded && !nextWatermark) {
      // If another tab cleared localStorage while this tab was open, re-anchor just before
      // this live event so newly arriving updates still register as unread.
      const evMs = Date.parse(ev.timestamp);
      const anchorIso = !Number.isNaN(evMs) ? new Date(evMs - 1).toISOString() : now();
      nextWatermark = { lastReadAt: anchorIso, readIds: [] };
      writeWatermark(subject, nextWatermark, storage);
    }
    let nextToasts = state.toasts;
    if (shouldSpawnToast(ev) && !seenToastIds.has(ev.id)) {
      seenToastIds.add(ev.id);
      nextToasts = enqueueToast(state.toasts, ev, ACTIVITY_MAX_TOASTS);
    }
    setState({
      ...state,
      items: nextItems,
      toasts: nextToasts,
      watermark: nextWatermark,
    });
  };

  const handleReconnect = async () => {
    if (!active) {
      return;
    }
    if (!loaded) {
      await loadInitial();
      return;
    }
    initialAbort?.abort();
    reconnectAbort?.abort();
    const controller = new AbortController();
    reconnectAbort = controller;

    const latest = latestActivityTimestamp(state.items);
    const latestMs = latest ? Date.parse(latest) : Number.NaN;
    const since = !Number.isNaN(latestMs)
      ? new Date(latestMs - 1000).toISOString()
      : undefined;
    const params: ActivityQueryParams = since
      ? { since, limit: INITIAL_FETCH_LIMIT }
      : { limit: INITIAL_FETCH_LIMIT };

    let outcome: ActivityFetchOutcome;
    try {
      outcome = await fetcher(params, controller.signal);
    } catch {
      if (!active || controller.signal.aborted) {
        return;
      }
      outcome = {
        ok: false,
        error: {
          status: 0,
          code: "network_error",
          message: "Unable to refresh recent activity. Check connectivity and retry.",
        },
      };
    } finally {
      if (reconnectAbort === controller) {
        reconnectAbort = null;
      }
    }

    if (!active || controller.signal.aborted) {
      return;
    }

    if (!outcome.ok) {
      setState({
        ...state,
        error: outcome.error,
      });
      return;
    }

    const response = outcome.data;
    recordServerTimestamp(response.generatedAt);
    recordServerTimestamp(latestActivityTimestamp(response.items));
    const capacity =
      typeof response.retentionCapacity === "number" && response.retentionCapacity > 0
        ? response.retentionCapacity
        : state.retentionCapacity;

    // Catch-up merges missed items into the feed without spawning retroactive toasts.
    setState({
      ...state,
      items: mergeActivityEvents(state.items, response.items, ACTIVITY_MAX_ITEMS),
      error: null,
      retentionCapacity: capacity,
    });
  };

  const handleStorageEvent = (key: string | null, newValue: string | null) => {
    if (!active) {
      return;
    }
    if (key === null) {
      setState({
        ...state,
        watermark: readWatermark(subject, storage),
      });
      return;
    }
    if (key !== watermarkStorageKey(subject)) {
      return;
    }
    if (newValue === null) {
      setState({
        ...state,
        watermark: readWatermark(subject, storage),
      });
      return;
    }
    const parsed = parseWatermark(newValue);
    if (!parsed) {
      return;
    }
    setState({
      ...state,
      watermark: parsed,
    });
  };

  const markRead = (ev: ActivityEvent) => {
    if (!active) {
      return;
    }
    const existing = state.watermark ?? readWatermark(subject, storage);
    if (!loaded && !existing) {
      pendingReadEvents.push(ev);
      return;
    }
    const base = existing ?? ensureWatermark(lastServerTimestamp ?? now());
    const next = markEventReadInWatermark(base, ev);
    if (next === base && state.watermark === base) {
      return;
    }
    writeWatermark(subject, next, storage);
    setState({
      ...state,
      watermark: next,
    });
  };

  const markAllRead = () => {
    if (!active) {
      return;
    }
    const existing = state.watermark ?? readWatermark(subject, storage);
    const next = markAllReadInWatermark(state.items, now(), existing, lastServerTimestamp);
    writeWatermark(subject, next, storage);
    setState({
      ...state,
      watermark: next,
    });
  };

  const dismissToast = (id: string) => {
    if (!active) {
      return;
    }
    const nextToasts = state.toasts.filter((item) => item.id !== id);
    if (nextToasts.length === state.toasts.length) {
      return;
    }
    setState({
      ...state,
      toasts: nextToasts,
    });
  };

  return {
    getState: () => state,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    init,
    retry,
    handleLiveEvent,
    handleReconnect,
    handleStorageEvent,
    markRead,
    markAllRead,
    dismissToast,
    dispose: () => {
      active = false;
      initialAbort?.abort();
      initialAbort = null;
      reconnectAbort?.abort();
      reconnectAbort = null;
    },
  };
}

export interface ActivityContextValue {
  items: ActivityEvent[];
  loading: boolean;
  error: ParsedApiError | null;
  retentionCapacity: number;
  unreadCount: number;
  highestUnreadSeverity: ActivitySeverity | null;
  isUnread: (ev: ActivityEvent) => boolean;
  markRead: (ev: ActivityEvent) => void;
  markAllRead: () => void;
  retry: () => void;
  toasts: ActivityEvent[];
  dismissToast: (id: string) => void;
}

const DEFAULT_ACTIVITY_CONTEXT: ActivityContextValue = {
  items: [],
  loading: false,
  error: null,
  retentionCapacity: DEFAULT_RETENTION_CAPACITY,
  unreadCount: 0,
  highestUnreadSeverity: null,
  isUnread: () => false,
  markRead: () => {},
  markAllRead: () => {},
  retry: () => {},
  toasts: [],
  dismissToast: () => {},
};

export const ActivityContext = createContext<ActivityContextValue>(DEFAULT_ACTIVITY_CONTEXT);

async function browserFetchActivity(
  params: ActivityQueryParams,
  signal: AbortSignal,
): Promise<ActivityFetchOutcome> {
  const result = await createBrowserApiClient().getActivity(params, { signal });
  if (result.error || !result.data) {
    return {
      ok: false,
      error: parseApiError(result.error, result.response.status),
    };
  }
  return {
    ok: true,
    data: result.data,
  };
}

export interface ActivityProviderProps {
  subject: string;
  children: ReactNode;
}

export function ActivityProvider({ subject, children }: ActivityProviderProps) {
  const { revision, lastEvent, subscribeActivity } = useFleetEvents();

  const controller = useMemo(
    () =>
      createActivityController({
        subject,
        fetcher: browserFetchActivity,
      }),
    [subject],
  );

  const state = useSyncExternalStore(
    controller.subscribe,
    controller.getState,
    controller.getState,
  );

  useEffect(() => {
    void controller.init();
    return () => {
      controller.dispose();
    };
  }, [controller]);

  useEffect(() => {
    return subscribeActivity((ev) => {
      controller.handleLiveEvent(ev);
    });
  }, [controller, subscribeActivity]);

  const seenRevisionRef = useRef(revision);
  useEffect(() => {
    if (revision === seenRevisionRef.current) {
      return;
    }
    seenRevisionRef.current = revision;
    if (isReconnectReloadEvent(lastEvent)) {
      void controller.handleReconnect();
    }
  }, [controller, revision, lastEvent]);

  useEffect(() => {
    if (typeof window === "undefined") {
      return;
    }
    const onStorage = (event: StorageEvent) => {
      controller.handleStorageEvent(event.key, event.newValue);
    };
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener("storage", onStorage);
    };
  }, [controller]);

  const isUnread = useCallback(
    (ev: ActivityEvent) => isActivityUnread(ev, state.watermark),
    [state.watermark],
  );

  const unreadCount = useMemo(
    () => countUnread(state.items, state.watermark),
    [state.items, state.watermark],
  );

  const highestUnreadSeverity = useMemo(
    () => computeHighestUnreadSeverity(state.items, state.watermark),
    [state.items, state.watermark],
  );

  const value = useMemo<ActivityContextValue>(
    () => ({
      items: state.items,
      loading: state.loading,
      error: state.error,
      retentionCapacity: state.retentionCapacity,
      unreadCount,
      highestUnreadSeverity,
      isUnread,
      markRead: controller.markRead,
      markAllRead: controller.markAllRead,
      retry: () => {
        void controller.retry();
      },
      toasts: state.toasts,
      dismissToast: controller.dismissToast,
    }),
    [state, unreadCount, highestUnreadSeverity, isUnread, controller],
  );

  return <ActivityContext.Provider value={value}>{children}</ActivityContext.Provider>;
}

export function useActivity(): ActivityContextValue {
  return useContext(ActivityContext);
}
