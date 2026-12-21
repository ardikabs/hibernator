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

function loadCurrentUser(): Promise<CurrentUserResponse | null> {
  if (cachedUser) {
    return Promise.resolve(cachedUser);
  }
  if (!currentUserRequest) {
    currentUserRequest = createBrowserApiClient()
      .GET("/api/v1/me")
      .then((res) => res.data ?? null)
      .catch(() => null)
      .then((me) => {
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

/** Clears the shared /me cache (intended for tests). */
export function resetCurrentUserCache(): void {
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
