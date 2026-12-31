"use client";

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import type { ActivityEvent, FleetStreamEvent, FleetStreamEventType } from "@/lib/api/types";
import { useBasePath } from "@/components/base-path-context";
import { withBasePath } from "@/lib/base-path";
import { createStreamRecovery } from "@/lib/auth/refresh-client";
import { createReconnectTracker, createReloadEvent } from "@/lib/hooks/reconnect-tracker";
import { createSyncClock, type SyncClock, type SyncTimes } from "@/lib/views/sync-status";

export type FleetStreamConnectionState = "connecting" | "connected" | "reconnecting" | "error";

export type ActivityEventListener = (event: ActivityEvent) => void;

export interface FleetEventsContextValue {
  status: FleetStreamConnectionState;
  revision: number;
  /** When the console last heard from the server, and when it expects to next, by the browser's clock. */
  sync: SyncTimes | null;
  /** Display version of the controller serving the stream (e.g. "v1.13.0"), learned from heartbeats. */
  controllerVersion: string | null;
  lastEvent: FleetStreamEvent | null;
  /** Subscribe to live "activity" SSE events without bumping page-level revision refreshes. */
  subscribeActivity: (listener: ActivityEventListener) => () => void;
}

export const STREAM_EVENT_TYPES: readonly FleetStreamEventType[] = [
  "heartbeat",
  "plan.updated",
  "plan.deleted",
  "exception.updated",
  "exception.deleted",
  "connector.updated",
  "connector.deleted",
  "activity",
];

const NOOP_UNSUBSCRIBE = () => {};

export const FleetEventsContext = createContext<FleetEventsContextValue>({
  status: "connecting",
  revision: 0,
  sync: null,
  controllerVersion: null,
  lastEvent: null,
  subscribeActivity: () => NOOP_UNSUBSCRIBE,
});

export function parseFleetEvent(
  raw: string,
  fallbackType?: FleetStreamEventType,
): FleetStreamEvent | null {
  try {
    const parsed = JSON.parse(raw) as Partial<FleetStreamEvent>;
    const type = parsed.type ?? fallbackType;
    if (!type) {
      return null;
    }
    return {
      type,
      resourceKind: parsed.resourceKind,
      namespace: parsed.namespace,
      name: parsed.name,
      phase: parsed.phase,
      resourceVersion: parsed.resourceVersion,
      controllerVersion:
        typeof parsed.controllerVersion === "string" && parsed.controllerVersion.trim() !== ""
          ? parsed.controllerVersion.trim()
          : undefined,
      activity:
        parsed.activity && typeof parsed.activity === "object" && !Array.isArray(parsed.activity)
          ? parsed.activity
          : undefined,
      timestamp: typeof parsed.timestamp === "string" ? parsed.timestamp : new Date().toISOString(),
    };
  } catch {
    return null;
  }
}

export interface IncomingFleetEventDispatch {
  raw: string;
  fallbackType?: FleetStreamEventType;
  nowMs: number;
  clock: SyncClock;
  onConnected: () => void;
  onControllerVersion: (version: string) => void;
  onSync: (times: SyncTimes) => void;
  onActivity: (event: ActivityEvent) => void;
  onFleetChange: (event: FleetStreamEvent) => void;
}

/**
 * Routes a single SSE message frame. Heartbeats refresh the sync clock only;
 * activity frames refresh the sync clock and notify activity listeners without
 * triggering page-level revision refreshes.
 */
export function dispatchIncomingFleetEvent({
  raw,
  fallbackType,
  nowMs,
  clock,
  onConnected,
  onControllerVersion,
  onSync,
  onActivity,
  onFleetChange,
}: IncomingFleetEventDispatch): void {
  onConnected();
  const parsed = parseFleetEvent(raw, fallbackType);

  if (parsed?.controllerVersion) {
    onControllerVersion(parsed.controllerVersion);
  }

  if (parsed?.type === "heartbeat") {
    onSync(clock.beat(nowMs));
    return;
  }

  onSync(clock.change(nowMs));
  if (!parsed) {
    return;
  }

  if (parsed.type === "activity") {
    if (parsed.activity) {
      onActivity(parsed.activity);
    }
    return;
  }

  onFleetChange(parsed);
}

export interface FleetEventsProviderProps {
  children: ReactNode;
  streamUrl?: string;
}

export function FleetEventsProvider({
  children,
  streamUrl: streamUrlOverride,
}: FleetEventsProviderProps) {
  const basePath = useBasePath();
  const streamUrl = streamUrlOverride ?? withBasePath("/api/v1/stream/events", basePath);
  const [status, setStatus] = useState<FleetStreamConnectionState>("connecting");
  const [revision, setRevision] = useState(0);
  const [sync, setSync] = useState<SyncTimes | null>(null);
  const [controllerVersion, setControllerVersion] = useState<string | null>(null);
  const [lastEvent, setLastEvent] = useState<FleetStreamEvent | null>(null);
  const activityListenersRef = useRef<Set<ActivityEventListener>>(new Set());

  const subscribeActivity = useCallback((listener: ActivityEventListener) => {
    activityListenersRef.current.add(listener);
    return () => {
      activityListenersRef.current.delete(listener);
    };
  }, []);

  useEffect(() => {
    if (typeof window === "undefined" || typeof EventSource === "undefined") {
      return;
    }

    setStatus("connecting");
    // The stream only carries changes made while it is open. After a drop the
    // server may have missed events, so a reopen has to make the views reload.
    const reconnects = createReconnectTracker();
    const clock = createSyncClock();
    let detach: () => void = () => {};

    const connect = () => {
      detach();
      const current = new EventSource(streamUrl, { withCredentials: true });

      const handleIncoming = (event: MessageEvent<string>, fallbackType?: FleetStreamEventType) => {
        dispatchIncomingFleetEvent({
          raw: event.data,
          fallbackType,
          nowMs: Date.now(),
          clock,
          onConnected: () => setStatus("connected"),
          onControllerVersion: setControllerVersion,
          onSync: setSync,
          onActivity: (activity) => {
            for (const listener of activityListenersRef.current) {
              listener(activity);
            }
          },
          onFleetChange: (parsed) => {
            setLastEvent(parsed);
            setRevision((prev) => prev + 1);
          },
        });
      };

      const handleOpen = () => {
        setStatus("connected");
        recovery.opened();
        clock.reset();
        if (reconnects.open()) {
          setLastEvent(createReloadEvent());
          setRevision((prev) => prev + 1);
        }
      };

      const handleError = () => {
        reconnects.error();
        setStatus("reconnecting");
        if (current.readyState === EventSource.CLOSED) {
          // The browser does not retry a closed stream, and the usual reason is an expired
          // session. Try one refresh and one reconnect; giving up shows the error.
          void recovery.closed();
        }
      };

      const handleDefaultMessage = (event: MessageEvent<string>) => {
        handleIncoming(event);
      };

      current.addEventListener("open", handleOpen);
      current.addEventListener("error", handleError);
      current.addEventListener("message", handleDefaultMessage);

      const typedHandlers = STREAM_EVENT_TYPES.map((eventType) => {
        const listener = (event: Event) => {
          handleIncoming(event as MessageEvent<string>, eventType);
        };
        current.addEventListener(eventType, listener);
        return { eventType, listener };
      });

      detach = () => {
        current.removeEventListener("open", handleOpen);
        current.removeEventListener("error", handleError);
        current.removeEventListener("message", handleDefaultMessage);
        for (const { eventType, listener } of typedHandlers) {
          current.removeEventListener(eventType, listener);
        }
        current.close();
        detach = () => {};
      };
    };

    const recovery = createStreamRecovery({
      reconnect: connect,
      giveUp: () => setStatus("error"),
    });

    connect();

    return () => {
      recovery.dispose();
      detach();
    };
  }, [streamUrl]);

  const value = useMemo<FleetEventsContextValue>(
    () => ({
      status,
      revision,
      sync,
      controllerVersion,
      lastEvent,
      subscribeActivity,
    }),
    [status, revision, sync, controllerVersion, lastEvent, subscribeActivity],
  );

  return <FleetEventsContext.Provider value={value}>{children}</FleetEventsContext.Provider>;
}

export function useFleetEvents(): FleetEventsContextValue {
  return useContext(FleetEventsContext);
}
