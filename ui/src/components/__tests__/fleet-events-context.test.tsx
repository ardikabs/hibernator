import { describe, expect, it, vi } from "vitest";
import type { ActivityEvent } from "@/lib/api/types";
import {
  STREAM_EVENT_TYPES,
  dispatchIncomingFleetEvent,
  parseFleetEvent,
} from "@/components/fleet-events-context";
import { createSyncClock } from "@/lib/views/sync-status";

const SAMPLE_ACTIVITY: ActivityEvent = {
  id: "act-42",
  timestamp: "2026-12-31T03:00:00.000Z",
  category: "plan",
  kind: "plan.failed",
  severity: "error",
  resourceKind: "HibernatePlan",
  namespace: "prod",
  name: "billing",
  title: "billing entered Error",
  detail: "RDS stop timed out",
};

describe("FleetEventsContext activity isolation", () => {
  it("registers activity in STREAM_EVENT_TYPES and preserves the activity payload", () => {
    expect(STREAM_EVENT_TYPES).toContain("activity");

    const parsed = parseFleetEvent(
      JSON.stringify({
        type: "activity",
        resourceKind: "HibernatePlan",
        namespace: "prod",
        name: "billing",
        timestamp: SAMPLE_ACTIVITY.timestamp,
        activity: SAMPLE_ACTIVITY,
      }),
      "activity",
    );

    expect(parsed?.type).toBe("activity");
    expect(parsed?.activity).toEqual(SAMPLE_ACTIVITY);

    const withArrayActivity = parseFleetEvent(
      JSON.stringify({ type: "activity", activity: [] }),
      "activity",
    );
    expect(withArrayActivity?.activity).toBeUndefined();

    const withStringActivity = parseFleetEvent(
      JSON.stringify({ type: "activity", activity: "not-an-object" }),
      "activity",
    );
    expect(withStringActivity?.activity).toBeUndefined();
  });

  it("delivers activity frames to activity subscribers without triggering fleet revision refreshes", () => {
    const clock = createSyncClock();
    const onConnected = vi.fn();
    const onControllerVersion = vi.fn();
    const onSync = vi.fn();
    const onActivity = vi.fn();
    const onFleetChange = vi.fn();

    dispatchIncomingFleetEvent({
      raw: JSON.stringify({
        type: "activity",
        resourceKind: "HibernatePlan",
        namespace: "prod",
        name: "billing",
        timestamp: SAMPLE_ACTIVITY.timestamp,
        activity: SAMPLE_ACTIVITY,
      }),
      fallbackType: "activity",
      nowMs: 1_700_000_000_000,
      clock,
      onConnected,
      onControllerVersion,
      onSync,
      onActivity,
      onFleetChange,
    });

    expect(onConnected).toHaveBeenCalledTimes(1);
    expect(onSync).toHaveBeenCalledTimes(1);
    expect(onActivity).toHaveBeenCalledWith(SAMPLE_ACTIVITY);
    expect(onFleetChange).not.toHaveBeenCalled();
  });

  it("continues dispatching plan.updated to fleet change listeners without calling activity subscribers", () => {
    const clock = createSyncClock();
    const onActivity = vi.fn();
    const onFleetChange = vi.fn();

    dispatchIncomingFleetEvent({
      raw: JSON.stringify({
        type: "plan.updated",
        resourceKind: "HibernatePlan",
        namespace: "prod",
        name: "billing",
        timestamp: "2026-12-31T03:00:00.000Z",
      }),
      fallbackType: "plan.updated",
      nowMs: 1_700_000_005_000,
      clock,
      onConnected: vi.fn(),
      onControllerVersion: vi.fn(),
      onSync: vi.fn(),
      onActivity,
      onFleetChange,
    });

    expect(onActivity).not.toHaveBeenCalled();
    expect(onFleetChange).toHaveBeenCalledTimes(1);
    expect(onFleetChange.mock.calls[0][0].type).toBe("plan.updated");
  });
});
