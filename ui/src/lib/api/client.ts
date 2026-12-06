import createClient, { type Middleware } from "openapi-fetch";
import { refreshPossible, refreshSession, type RefreshResult } from "@/lib/auth/refresh-client";
import type { paths } from "./schema";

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

export function createBrowserApiClient(baseUrl = ""): ApiClient {
  const client = createClient<paths>({
    baseUrl,
    credentials: "same-origin",
  });
  client.use(createRefreshMiddleware());
  return client;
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
