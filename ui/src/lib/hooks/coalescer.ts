export interface Coalescer {
  // schedule runs the task once delayMs after the last call; calls inside
  // the window replace each other.
  schedule(): void;
  // cancel drops a pending run.
  cancel(): void;
}

// createCoalescer turns a burst of triggers into one trailing run. Fleet events
// arrive in bursts while a plan executes, and every one of them would otherwise
// start its own request for a state only the last of them still describes.
export function createCoalescer(task: () => void, delayMs: number): Coalescer {
  let timer: ReturnType<typeof setTimeout> | null = null;
  return {
    schedule() {
      if (timer !== null) {
        clearTimeout(timer);
      }
      timer = setTimeout(() => {
        timer = null;
        task();
      }, delayMs);
    },
    cancel() {
      if (timer !== null) {
        clearTimeout(timer);
        timer = null;
      }
    },
  };
}
