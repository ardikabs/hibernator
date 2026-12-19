"use client";

import { useRouter } from "next/navigation";
import { useMemo } from "react";
import { withBasePathHref } from "@/lib/base-path";
import { useBasePath } from "./base-path-context";

type Router = ReturnType<typeof useRouter>;

// useRouter whose push/replace/prefetch accept app paths ("/plans/x") and add the gateway sub-path.
export function useAppRouter(): Router {
  const router = useRouter();
  const basePath = useBasePath();
  return useMemo<Router>(
    () => ({
      back: () => router.back(),
      forward: () => router.forward(),
      refresh: () => router.refresh(),
      get bfcacheId() {
        return router.bfcacheId;
      },
      push: (href, options) => router.push(withBasePathHref(href, basePath), options),
      replace: (href, options) => router.replace(withBasePathHref(href, basePath), options),
      prefetch: (href, options) => router.prefetch(withBasePathHref(href, basePath), options),
    }),
    [router, basePath],
  );
}
