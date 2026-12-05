import { useEffect, useState } from "react";

export interface LatestRequest {
  // begin aborts the previous request and returns the signal for the new one.
  begin(): AbortSignal;
  // cancel aborts the in-flight request, if any.
  cancel(): void;
}

// createLatestRequest keeps only the most recent request alive, so a slow
// response for a superseded filter (e.g. a 403 for a half-typed namespace)
// can never overwrite the result of the newer one.
export function createLatestRequest(): LatestRequest {
  let current: AbortController | null = null;
  return {
    begin() {
      current?.abort();
      current = new AbortController();
      return current.signal;
    },
    cancel() {
      current?.abort();
      current = null;
    },
  };
}

// useLatestRequest returns a stable begin() and aborts the in-flight request on unmount.
export function useLatestRequest(): () => AbortSignal {
  const [tracker] = useState(createLatestRequest);
  useEffect(() => () => tracker.cancel(), [tracker]);
  return tracker.begin;
}

// useDebouncedValue returns value once it has stopped changing for delayMs.
export function useDebouncedValue<T>(value: T, delayMs = 300): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), delayMs);
    return () => clearTimeout(timer);
  }, [value, delayMs]);
  return debounced;
}
