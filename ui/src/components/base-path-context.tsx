"use client";

import { createContext, useContext, type ReactNode } from "react";
import { setClientAuthMode, type AuthMode } from "@/lib/auth/client-mode";
import { normalizeBasePath, setClientBasePath } from "@/lib/base-path";

const AppContext = createContext<{ basePath: string }>({ basePath: "" });

// Components read the gateway sub-path and auth mode through useBasePath(). Non-React
// callers (the openapi client, sign-out, refresh, stream recovery) read browser-only runtime values,
// written here only when a window exists, so server renders never touch module state. They are set
// during render, not in an effect, because child effects (first API calls) run before a parent's
// effect would.
export function BasePathProvider({
  basePath,
  authMode = "session",
  children,
}: {
  basePath: string;
  authMode?: AuthMode;
  children: ReactNode;
}) {
  const normalized = normalizeBasePath(basePath);
  if (typeof window !== "undefined") {
    setClientBasePath(normalized);
    setClientAuthMode(authMode);
  }
  return <AppContext.Provider value={{ basePath: normalized }}>{children}</AppContext.Provider>;
}

export function useBasePath(): string {
  return useContext(AppContext).basePath;
}
