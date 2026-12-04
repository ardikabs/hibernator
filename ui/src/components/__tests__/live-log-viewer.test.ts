import { describe, expect, it } from "vitest";
import { describeStreamError } from "@/components/live-log-viewer";

// EventSource readyState values; EventSource itself is not defined under node.
const CONNECTING = 0;
const CLOSED = 2;

describe("describeStreamError", () => {
  it("says the browser is reconnecting while the EventSource is still retrying", () => {
    expect(describeStreamError(CONNECTING)).toMatch(/trying again/i);
    expect(describeStreamError(CONNECTING)).not.toMatch(/stopped|reload/i);
  });

  it("says the stream will not reconnect once the EventSource is CLOSED", () => {
    const message = describeStreamError(CLOSED);
    expect(message).toMatch(/stopped following/i);
    expect(message).toMatch(/reload the page/i);
    expect(message).not.toMatch(/trying again/i);
  });
});
