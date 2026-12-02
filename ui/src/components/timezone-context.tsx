"use client";

import { createContext, useContext, useEffect, useState, type ReactNode } from "react";

export type TimezoneDisplayMode = "both" | "plan" | "viewer";

interface TimezoneContextValue {
  mode: TimezoneDisplayMode;
  setMode: (mode: TimezoneDisplayMode) => void;
  viewerTimezone: string;
}

const STORAGE_KEY = "hibernator.timezoneMode";

const TimezoneContext = createContext<TimezoneContextValue>({
  mode: "both",
  setMode: () => {},
  viewerTimezone: "UTC",
});

function detectViewerTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

export function TimezoneProvider({ children }: { children: ReactNode }) {
  const [mode, setModeState] = useState<TimezoneDisplayMode>("both");
  const [viewerTimezone, setViewerTimezone] = useState<string>("UTC");

  useEffect(() => {
    setViewerTimezone(detectViewerTimezone());
    try {
      const saved = window.localStorage.getItem(STORAGE_KEY);
      if (saved === "both" || saved === "plan" || saved === "viewer") {
        setModeState(saved);
      }
    } catch {
      // Ignore storage failures in restricted browser contexts.
    }
  }, []);

  function setMode(next: TimezoneDisplayMode) {
    setModeState(next);
    try {
      window.localStorage.setItem(STORAGE_KEY, next);
    } catch {
      // Ignore storage failures.
    }
  }

  return (
    <TimezoneContext.Provider value={{ mode, setMode, viewerTimezone }}>
      {children}
    </TimezoneContext.Provider>
  );
}

export function useTimezonePreference(): TimezoneContextValue {
  return useContext(TimezoneContext);
}
