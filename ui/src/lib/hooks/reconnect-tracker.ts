import type { FleetStreamEvent } from "@/lib/api/types";

export interface ReconnectTracker {
  // error records that the stream dropped, so state may have changed unseen.
  error(): void;
  // open reports whether this open follows a drop and views must reload.
  open(): boolean;
}

// createReconnectTracker tells a first connection apart from a reconnection.
// A stream only carries changes made while it is open, so after a drop the
// views hold state that may be stale and must be reloaded once it is back.
export function createReconnectTracker(): ReconnectTracker {
  let dropped = false;
  return {
    error() {
      dropped = true;
    },
    open() {
      const reload = dropped;
      dropped = false;
      return reload;
    },
  };
}

// createReloadEvent stands in for the changes missed during a drop. An event
// naming no object is read by every page as "something changed, reload".
export function createReloadEvent(now: Date = new Date()): FleetStreamEvent {
  return { type: "plan.updated", timestamp: now.toISOString() };
}
