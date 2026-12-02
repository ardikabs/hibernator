import { describe, expect, it } from "vitest";
import { createLatestRequest } from "@/lib/hooks/latest-request";

describe("createLatestRequest", () => {
  it("aborts the superseded request when a new one begins", () => {
    const tracker = createLatestRequest();
    const first = tracker.begin();
    const second = tracker.begin();

    expect(first.aborted).toBe(true);
    expect(second.aborted).toBe(false);
  });

  it("aborts the in-flight request on cancel and starts fresh afterwards", () => {
    const tracker = createLatestRequest();
    const inFlight = tracker.begin();
    tracker.cancel();
    expect(inFlight.aborted).toBe(true);

    tracker.cancel();
    expect(tracker.begin().aborted).toBe(false);
  });
});
