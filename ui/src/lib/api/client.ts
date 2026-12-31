import createClient, { type Middleware } from "openapi-fetch";
import { refreshPossible, refreshSession, type RefreshResult } from "@/lib/auth/refresh-client";
import { getClientAuthMode, setClientAuthMode, type AuthMode } from "@/lib/auth/client-mode";
import { guardedReload, RELOAD_GUARD_KEY, RELOAD_GUARD_MAX, RELOAD_GUARD_WINDOW_MS, type ReloadGuardOptions } from "@/lib/auth/reload-guard";
import { getClientBasePath } from "@/lib/base-path";
import type { paths } from "./schema";
import type { ActivityQueryParams, AuditQueryParams } from "./types";

// "session" is the BFF's own cookie login; "auth-proxy" is the stateless mode behind oauth2-proxy.
export { getClientAuthMode, setClientAuthMode, type AuthMode };

export function createAcceptJsonMiddleware(): Middleware {
  return {
    onRequest({ request }) {
      if (request.headers.has("Accept")) {
        return;
      }
      request.headers.set("Accept", "application/json");
    },
  };
}

export { RELOAD_GUARD_KEY, RELOAD_GUARD_MAX, RELOAD_GUARD_WINDOW_MS };

export type UnauthorizedReloadOptions = ReloadGuardOptions;

// A 401 in auth-proxy mode means the proxy session ended: reload so the proxy can sign the user in
// again, bounded by guardedReload (at most 2 reloads per rolling 5 minutes).
export function createUnauthorizedReloadMiddleware(options: UnauthorizedReloadOptions = {}): Middleware {
  return {
    onResponse({ response }) {
      if (response.status === 401) {
        guardedReload(options);
      }
    },
  };
}

export type ApiClient = ReturnType<typeof createClient<paths>>;

export interface RefreshMiddlewareOptions {
  refresh?: () => Promise<RefreshResult>;
  // Sends the retried request. Defaults to the global fetch, like the client itself.
  fetchImpl?: (request: Request) => Promise<Response>;
}

// createRefreshMiddleware answers a 401 by renewing the session once and sending the same request
// once more. It keeps a copy of each request because a body can be read only once. The retry goes
// straight to fetch, not back through the client, so it can never retry again: a second 401, a
// refresh that fails, or refresh being off all leave the 401 for the page to handle as before.
export function createRefreshMiddleware(options: RefreshMiddlewareOptions = {}): Middleware {
  const refresh = options.refresh ?? (() => refreshSession());
  const send = options.fetchImpl ?? ((request: Request) => fetch(request));
  const copies = new WeakMap<Request, Request>();

  return {
    onRequest({ request }) {
      if (!refreshPossible()) {
        return;
      }
      try {
        copies.set(request, request.clone());
      } catch {
        // A request whose body was already used cannot be replayed; its 401 simply surfaces.
      }
    },
    async onResponse({ request, response }) {
      if (response.status !== 401) {
        return;
      }
      const copy = copies.get(request);
      copies.delete(request);
      if (!copy) {
        return;
      }
      const result = await refresh();
      if (!result.ok) {
        return;
      }
      return send(copy);
    },
  };
}

function fetchActivity(
  client: ApiClient,
  params?: ActivityQueryParams,
  options?: { signal?: AbortSignal },
) {
  return client.GET("/api/v1/activity", {
    params: params ? { query: params } : undefined,
    signal: options?.signal,
  });
}

function fetchAudit(
  client: ApiClient,
  params?: AuditQueryParams,
  options?: { signal?: AbortSignal },
) {
  return client.GET("/api/v1/audit", {
    params: params ? { query: params } : undefined,
    signal: options?.signal,
  });
}

export type BrowserApiClient = ApiClient & {
  getActivity: (
    params?: ActivityQueryParams,
    options?: { signal?: AbortSignal },
  ) => ReturnType<typeof fetchActivity>;
  getAudit: (
    params?: AuditQueryParams,
    options?: { signal?: AbortSignal },
  ) => ReturnType<typeof fetchAudit>;
};

export function createBrowserApiClient(
  baseUrl: string = getClientBasePath(),
  authMode: AuthMode = getClientAuthMode(),
): BrowserApiClient {
  const client = createClient<paths>({
    baseUrl,
    credentials: "same-origin",
  });
  client.use(createAcceptJsonMiddleware());
  client.use(authMode === "auth-proxy" ? createUnauthorizedReloadMiddleware() : createRefreshMiddleware());
  return Object.assign(client, {
    getActivity: (params?: ActivityQueryParams, options?: { signal?: AbortSignal }) =>
      fetchActivity(client, params, options),
    getAudit: (params?: AuditQueryParams, options?: { signal?: AbortSignal }) =>
      fetchAudit(client, params, options),
  });
}

export function createServerApiClient(apiUrl: string, token?: string): ApiClient {
  const headers: Record<string, string> = {};
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  return createClient<paths>({
    baseUrl: apiUrl.replace(/\/+$/, ""),
    headers,
  });
}
