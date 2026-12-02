import { describe, expect, it } from "vitest";
import { describeStreamError } from "@/components/live-log-viewer";

// EventSource readyState values; EventSource itself is not defined under node.
const CONNECTING = 0;
const CLOSED = 2;

describe("describeStreamError", () => {
  it("says the browser is reconnecting while the EventSource is still retrying", () => {
    expect(describeStreamError(CONNECTING)).toMatch(/reconnect/i);
    expect(describeStreamError(CONNECTING)).not.toMatch(/will not reconnect/i);
  });

  it("says the stream will not reconnect once the EventSource is CLOSED", () => {
    const message = describeStreamError(CLOSED);
    expect(message).toMatch(/will not reconnect/i);
    expect(message).not.toMatch(/waiting to reconnect/i);
  });
});
