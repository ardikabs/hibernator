import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createCoalescer } from "../coalescer";

describe("createCoalescer", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("runs a burst of triggers once, after the last one", () => {
    const task = vi.fn();
    const coalescer = createCoalescer(task, 200);

    coalescer.schedule();
    vi.advanceTimersByTime(150);
    coalescer.schedule();
    vi.advanceTimersByTime(150);
    coalescer.schedule();
    expect(task).not.toHaveBeenCalled();

    vi.advanceTimersByTime(199);
    expect(task).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(task).toHaveBeenCalledTimes(1);
  });

  it("runs again for a trigger that comes after the burst settled", () => {
    const task = vi.fn();
    const coalescer = createCoalescer(task, 100);

    coalescer.schedule();
    vi.advanceTimersByTime(100);
    coalescer.schedule();
    vi.advanceTimersByTime(100);
    expect(task).toHaveBeenCalledTimes(2);
  });

  it("drops a pending run when cancelled", () => {
    const task = vi.fn();
    const coalescer = createCoalescer(task, 100);

    coalescer.schedule();
    coalescer.cancel();
    vi.advanceTimersByTime(1000);
    expect(task).not.toHaveBeenCalled();
  });
});
