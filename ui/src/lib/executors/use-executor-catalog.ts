"use client";

import { useEffect, useState } from "react";
import { createBrowserApiClient } from "@/lib/api/client";
import { FALLBACK_EXECUTORS, type ExecutorSummary } from "./catalog";

export interface ExecutorCatalog {
  executors: readonly ExecutorSummary[];
  /** "loading" until the API answers, "server" with schemas, "fallback" without. */
  source: "loading" | "server" | "fallback";
}

// One request per page load: the catalog is the same for everyone and only changes on upgrade.
let pending: Promise<ExecutorCatalog> | null = null;

function loadCatalog(): Promise<ExecutorCatalog> {
  if (!pending) {
    pending = createBrowserApiClient()
      .GET("/api/v1/executors")
      .then(({ data }): ExecutorCatalog => {
        if (data && Array.isArray(data.items) && data.items.length > 0) {
          return { executors: data.items, source: "server" };
        }
        pending = null;
        return { executors: FALLBACK_EXECUTORS, source: "fallback" };
      })
      .catch((): ExecutorCatalog => {
        pending = null;
        return { executors: FALLBACK_EXECUTORS, source: "fallback" };
      });
  }
  return pending;
}

/** The executor catalog from GET /api/v1/executors, or the built-in list if that fails. */
export function useExecutorCatalog(): ExecutorCatalog {
  const [catalog, setCatalog] = useState<ExecutorCatalog>({ executors: FALLBACK_EXECUTORS, source: "loading" });
  useEffect(() => {
    let active = true;
    void loadCatalog().then((c) => {
      if (active) {
        setCatalog(c);
      }
    });
    return () => {
      active = false;
    };
  }, []);
  return catalog;
}
