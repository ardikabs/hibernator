"use client";

import { useCallback, useEffect, useState } from "react";
import { createBrowserApiClient } from "@/lib/api/client";
import type { CurrentUserResponse } from "@/lib/api/types";

export interface CurrentUserState {
  data: CurrentUserResponse | null;
  loading: boolean;
  error: boolean;
  retry: () => void;
}

// /me is the same for every component on a page, so it is fetched once and shared.
let cachedUser: CurrentUserResponse | null = null;
let currentUserRequest: Promise<CurrentUserResponse | null> | null = null;
let activeSubject: string | null = null;
let cacheGeneration = 0;
const cacheListeners = new Set<() => void>();

function notifyCacheListeners(): void {
  for (const listener of [...cacheListeners]) {
    listener();
  }
}

function loadCurrentUser(): Promise<CurrentUserResponse | null> {
  if (cachedUser) {
    return Promise.resolve(cachedUser);
  }
  if (!currentUserRequest) {
    const generation = cacheGeneration;
    currentUserRequest = createBrowserApiClient()
      .GET("/api/v1/me")
      .then((res) => res.data ?? null)
      .catch(() => null)
      .then((me) => {
        if (generation !== cacheGeneration) {
          return null;
        }
        if (me) {
          cachedUser = me;
        } else {
          // Let the next mount or explicit retry try again instead of caching a failure.
          currentUserRequest = null;
        }
        return me;
      });
  }
  return currentUserRequest;
}

/**
 * Clears the shared /me cache and triggers a fresh fetch across mounted hooks when the
 * server-verified principal subject changes (e.g. another user signed in via another tab).
 */
export function syncCurrentUserSubject(subject: string): void {
  if (!subject) {
    return;
  }
  const previousSubject = activeSubject;
  activeSubject = subject;
  const staleCachedUser = cachedUser !== null && cachedUser.subject !== subject;
  const subjectChanged = previousSubject !== null && previousSubject !== subject;
  if (staleCachedUser || subjectChanged) {
    cacheGeneration += 1;
    cachedUser = null;
    currentUserRequest = null;
    notifyCacheListeners();
  }
}

/** Clears the shared /me cache (intended for tests). */
export function resetCurrentUserCache(): void {
  cacheGeneration += 1;
  activeSubject = null;
  cachedUser = null;
  currentUserRequest = null;
}

/** The signed-in user's /me with loading, error, and retry support. */
export function useCurrentUserState(): CurrentUserState {
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<{
    data: CurrentUserResponse | null;
    loading: boolean;
    error: boolean;
  }>(() =>
    cachedUser
      ? { data: cachedUser, loading: false, error: false }
      : { data: null, loading: true, error: false },
  );

  useEffect(() => {
    const onInvalidate = () => {
      setAttempt((n) => n + 1);
    };
    cacheListeners.add(onInvalidate);
    return () => {
      cacheListeners.delete(onInvalidate);
    };
  }, []);

  useEffect(() => {
    if (cachedUser) {
      setState({ data: cachedUser, loading: false, error: false });
      return;
    }
    let cancelled = false;
    setState((prev) => (prev.loading ? prev : { data: null, loading: true, error: false }));
    void loadCurrentUser().then((value) => {
      if (!cancelled) {
        setState({ data: value, loading: false, error: value === null });
      }
    });
    return () => {
      cancelled = true;
    };
  }, [attempt]);

  const retry = useCallback(() => {
    if (!cachedUser) {
      setAttempt((n) => n + 1);
    }
  }, []);

  return { ...state, retry };
}

/** The signed-in user's /me, or null while loading or when it failed. */
export function useCurrentUser(): CurrentUserResponse | null {
  return useCurrentUserState().data;
}
