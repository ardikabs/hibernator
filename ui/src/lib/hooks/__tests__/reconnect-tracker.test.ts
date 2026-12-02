import { describe, expect, it } from "vitest";
import { isFleetEventRelevantToPlan } from "@/lib/views/plan-detail";
import { createReconnectTracker, createReloadEvent } from "../reconnect-tracker";

describe("createReconnectTracker", () => {
  it("does not ask for a reload on the first connection", () => {
    const tracker = createReconnectTracker();
    expect(tracker.open()).toBe(false);
  });

  it("asks for exactly one reload after the stream dropped", () => {
    const tracker = createReconnectTracker();
    tracker.open();
    tracker.error();
    expect(tracker.open()).toBe(true);
    expect(tracker.open()).toBe(false);
  });

  it("still reloads once when the stream failed several times before reopening", () => {
    const tracker = createReconnectTracker();
    tracker.error();
    tracker.error();
    tracker.error();
    expect(tracker.open()).toBe(true);
    expect(tracker.open()).toBe(false);
  });

  it("reloads after a drop that happened before the first successful open", () => {
    const tracker = createReconnectTracker();
    tracker.error();
    expect(tracker.open()).toBe(true);
  });
});

describe("createReloadEvent", () => {
  it("makes every plan page reload, whatever it is showing", () => {
    const event = createReloadEvent(new Date("2026-12-02T10:00:00Z"));
    expect(event.timestamp).toBe("2026-12-02T10:00:00.000Z");
    expect(isFleetEventRelevantToPlan(event, { namespace: "team-a", name: "db" })).toBe(true);
    expect(isFleetEventRelevantToPlan(event, { namespace: "team-b", name: "other" }, [])).toBe(true);
  });
});
