import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import createClient from "openapi-fetch";
import {
  RELOAD_GUARD_KEY,
  RELOAD_GUARD_WINDOW_MS,
  createAcceptJsonMiddleware,
  createRefreshMiddleware,
  createUnauthorizedReloadMiddleware,
} from "@/lib/api/client";
import { resetReloadGuardForTests } from "@/lib/auth/reload-guard";
import type { paths } from "@/lib/api/schema";
import { resetRefreshClientForTests, type RefreshResult } from "@/lib/auth/refresh-client";

const OK: RefreshResult = { ok: true, expiresAt: new Date("2026-12-06T10:05:00.000Z") };

// Each test is a page load: the per-page reload flag must not leak from one test into the next.
beforeEach(() => {
  resetReloadGuardForTests();
});

function json(status: number, body: unknown = {}): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

// A client wired the way createBrowserApiClient wires it, with the network and the refresh replaced.
function build(responses: Response[], refresh?: () => Promise<RefreshResult>) {
  const sent: Request[] = [];
  const queue = [...responses];
  const fetchImpl = vi.fn(async (request: Request) => {
    sent.push(request);
    return queue.shift() ?? json(500);
  });
  const client = createClient<paths>({ baseUrl: "http://ui.test", fetch: fetchImpl as never });
  client.use(createRefreshMiddleware({ refresh, fetchImpl: fetchImpl as never }));
  return { client, fetchImpl, sent };
}

beforeEach(() => {
  resetRefreshClientForTests();
  (globalThis as { document?: unknown }).document = { cookie: "hibernator_session_hint=1" };
});

afterEach(() => {
  delete (globalThis as { document?: unknown }).document;
});

describe("refresh middleware", () => {
  it("refreshes once on a 401 and retries the request once", async () => {
    const refresh = vi.fn(async () => OK);
    const { client, fetchImpl } = build([json(401), json(200, [])], refresh);

    const result = await client.GET("/api/v1/connectors");

    expect(refresh).toHaveBeenCalledTimes(1);
    expect(fetchImpl).toHaveBeenCalledTimes(2);
    expect(result.response.status).toBe(200);
    expect(result.error).toBeUndefined();
  });

  it("replays a request body on the retry", async () => {
    const refresh = vi.fn(async () => OK);
    const { client, sent } = build([json(401), json(200, {})], refresh);

    await client.POST("/api/v1/plans/{namespace}/{name}/actions/{action}", {
      params: { path: { namespace: "ns", name: "p", action: "suspend" } },
      body: { reason: "maintenance" },
    });

    expect(sent).toHaveLength(2);
    expect(await sent[0].text()).toContain("maintenance");
    expect(await sent[1].text()).toContain("maintenance");
    expect(sent[1].method).toBe("POST");
  });

  it("never retries twice: a 401 after the retry reaches the page", async () => {
    const refresh = vi.fn(async () => OK);
    const { client, fetchImpl } = build([json(401), json(401)], refresh);

    const result = await client.GET("/api/v1/connectors");

    expect(refresh).toHaveBeenCalledTimes(1);
    expect(fetchImpl).toHaveBeenCalledTimes(2);
    expect(result.response.status).toBe(401);
  });

  it("leaves a 401 alone after a failed refresh", async () => {
    for (const reason of ["unauthorized", "unavailable", "disabled"] as const) {
      const refresh = vi.fn(async (): Promise<RefreshResult> => ({ ok: false, reason }));
      const { client, fetchImpl } = build([json(401)], refresh);

      const result = await client.GET("/api/v1/connectors");

      expect(fetchImpl).toHaveBeenCalledTimes(1);
      expect(result.response.status).toBe(401);
    }
  });

  it("does not touch other statuses", async () => {
    const refresh = vi.fn(async () => OK);
    const { client } = build([json(403), json(500)], refresh);

    expect((await client.GET("/api/v1/connectors")).response.status).toBe(403);
    expect((await client.GET("/api/v1/connectors")).response.status).toBe(500);
    expect(refresh).not.toHaveBeenCalled();
  });

  it("makes no refresh attempt without the session hint cookie (fixed mode)", async () => {
    (globalThis as { document?: unknown }).document = { cookie: "" };
    const { client, fetchImpl } = build([json(401)], undefined);

    const result = await client.GET("/api/v1/connectors");

    // The 401 reached the page, and the only request sent was the original one.
    expect(result.response.status).toBe(401);
    expect(fetchImpl).toHaveBeenCalledTimes(1);
  });
});

describe("accept json middleware", () => {
  it("sends Accept: application/json unless the caller set one", async () => {
    const sent: Request[] = [];
    const fetchImpl = vi.fn(async (request: Request) => {
      sent.push(request);
      return json(200, []);
    });
    const client = createClient<paths>({ baseUrl: "http://ui.test", fetch: fetchImpl as never });
    client.use(createAcceptJsonMiddleware());

    await client.GET("/api/v1/connectors");
    await client.GET("/api/v1/connectors", { headers: { Accept: "text/csv" } });

    expect(sent[0].headers.get("Accept")).toBe("application/json");
    expect(sent[1].headers.get("Accept")).toBe("text/csv");
  });
});

describe("unauthorized reload middleware", () => {
  function setup(statuses: number[], now: () => number) {
    const store = new Map<string, string>();
    const storage = { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) };
    const reload = vi.fn();
    const queue = [...statuses];
    const fetchImpl = vi.fn(async () => json(queue.shift() ?? 200));
    const client = createClient<paths>({ baseUrl: "http://ui.test", fetch: fetchImpl as never });
    client.use(createUnauthorizedReloadMiddleware({ reload, storage, now }));
    return { client, reload, store };
  }

  it("reloads on a 401 and records the time", async () => {
    const { client, reload, store } = setup([401], () => 50_000);
    await client.GET("/api/v1/connectors");
    expect(reload).toHaveBeenCalledTimes(1);
    expect(JSON.parse(store.get(RELOAD_GUARD_KEY) ?? "[]")).toEqual([50_000]);
  });

  it("allows two reloads per rolling window, suppresses the third, and allows again after it", async () => {
    let t = 50_000;
    const { client, reload } = setup([401, 401, 401, 401], () => t);
    await client.GET("/api/v1/connectors");
    // Each reload loads a new page, so the per-page flag is reset before the next simulated page load.
    resetReloadGuardForTests();
    t += 3_000;
    await client.GET("/api/v1/connectors");
    expect(reload).toHaveBeenCalledTimes(2);
    resetReloadGuardForTests();
    t += 60_000;
    await client.GET("/api/v1/connectors");
    expect(reload).toHaveBeenCalledTimes(2);
    resetReloadGuardForTests();
    t += RELOAD_GUARD_WINDOW_MS;
    await client.GET("/api/v1/connectors");
    expect(reload).toHaveBeenCalledTimes(3);
  });

  it("never reloads when storage is unavailable", async () => {
    const reload = vi.fn();
    const fetchImpl = vi.fn(async () => json(401));
    const client = createClient<paths>({ baseUrl: "http://ui.test", fetch: fetchImpl as never });
    client.use(createUnauthorizedReloadMiddleware({ reload, storage: null }));
    await client.GET("/api/v1/connectors");
    const throwing = { getItem: () => { throw new Error("denied"); }, setItem: () => { throw new Error("denied"); } };
    client.use(createUnauthorizedReloadMiddleware({ reload, storage: throwing }));
    await client.GET("/api/v1/connectors");
    expect(reload).not.toHaveBeenCalled();
  });

  it("ignores other statuses", async () => {
    const { client, reload } = setup([200, 403, 500], () => 1);
    for (let i = 0; i < 3; i += 1) await client.GET("/api/v1/connectors");
    expect(reload).not.toHaveBeenCalled();
  });

  it("does nothing outside a browser when no reload is injected", async () => {
    const fetchImpl = vi.fn(async () => json(401));
    const client = createClient<paths>({ baseUrl: "http://ui.test", fetch: fetchImpl as never });
    client.use(createUnauthorizedReloadMiddleware());
    expect((await client.GET("/api/v1/connectors")).response.status).toBe(401);
  });
});

describe("browser client wiring", () => {
  it("auth-proxy mode reloads on 401 and never calls the refresh endpoint; session mode refreshes", async () => {
    const { createBrowserApiClient } = await import("@/lib/api/client");
    const calls: string[] = [];
    const reload = vi.fn();
    const store = new Map<string, string>();
    (globalThis as { window?: unknown }).window = {
      location: { reload },
      sessionStorage: { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => void store.set(k, v) },
    };
    const realFetch = globalThis.fetch;
    globalThis.fetch = (async (input: Request | string) => {
      const request = input as Request;
      calls.push(`${request.method} ${new URL(request.url, "http://ui.test").pathname} ${request.headers.get("Accept")}`);
      return json(401);
    }) as typeof fetch;
    try {
      await createBrowserApiClient("http://ui.test/hibernator", "auth-proxy").GET("/api/v1/connectors");
      expect(reload).toHaveBeenCalledTimes(1);
      expect(calls).toEqual(["GET /hibernator/api/v1/connectors application/json"]);

      calls.length = 0;
      reload.mockClear();
      await createBrowserApiClient("http://ui.test", "session").GET("/api/v1/connectors");
      expect(reload).not.toHaveBeenCalled();
      expect(calls).toEqual(["GET /api/v1/connectors application/json"]);
    } finally {
      globalThis.fetch = realFetch;
      delete (globalThis as { window?: unknown }).window;
    }
  });

  it("getActivity queries GET /api/v1/activity with optional query parameters", async () => {
    const { createBrowserApiClient } = await import("@/lib/api/client");
    const requestedUrls: string[] = [];
    const realFetch = globalThis.fetch;
    globalThis.fetch = (async (input: Request | string) => {
      const request = input as Request;
      requestedUrls.push(request.url);
      return json(200, {
        generatedAt: "2026-12-31T03:00:00.000Z",
        items: [],
        hasMore: false,
        retentionCapacity: 200,
      });
    }) as typeof fetch;
    try {
      const client = createBrowserApiClient("http://ui.test", "session");
      const result = await client.getActivity({
        namespace: "staging",
        category: "plan",
        since: "2026-12-31T02:00:00.000Z",
        limit: 100,
      });
      expect(result.error).toBeUndefined();
      expect(result.data?.retentionCapacity).toBe(200);
      expect(requestedUrls).toHaveLength(1);
      const url = new URL(requestedUrls[0]);
      expect(url.pathname).toBe("/api/v1/activity");
      expect(url.searchParams.get("namespace")).toBe("staging");
      expect(url.searchParams.get("category")).toBe("plan");
      expect(url.searchParams.get("since")).toBe("2026-12-31T02:00:00.000Z");
      expect(url.searchParams.get("limit")).toBe("100");
    } finally {
      globalThis.fetch = realFetch;
    }
  });

  it("getAudit queries GET /api/v1/audit with optional filter and pagination parameters", async () => {
    const { createBrowserApiClient } = await import("@/lib/api/client");
    const requestedUrls: string[] = [];
    const realFetch = globalThis.fetch;
    globalThis.fetch = (async (input: Request | string) => {
      const request = input as Request;
      requestedUrls.push(request.url);
      return json(200, {
        generatedAt: "2026-12-31T10:00:00.000Z",
        items: [],
        total: 0,
        limit: 50,
        offset: 50,
        hasMore: false,
        store: {
          backend: "valkey",
          capacity: 10000,
          retentionDays: 30,
          webhookCaptureEnabled: true,
        },
        facets: {
          namespaces: ["staging"],
          actors: ["github:alice"],
        },
      });
    }) as typeof fetch;
    try {
      const client = createBrowserApiClient("http://ui.test", "session");
      const result = await client.getAudit({
        source: "kubernetes",
        outcome: "denied",
        resourceKind: "HibernatePlan",
        namespace: "staging",
        search: "web-app",
        from: "2026-12-24T10:00:00.000Z",
        limit: 50,
        offset: 50,
      });
      expect(result.error).toBeUndefined();
      expect(result.data?.store.backend).toBe("valkey");
      expect(result.data?.facets.namespaces).toEqual(["staging"]);
      expect(requestedUrls).toHaveLength(1);
      const url = new URL(requestedUrls[0]);
      expect(url.pathname).toBe("/api/v1/audit");
      expect(url.searchParams.get("source")).toBe("kubernetes");
      expect(url.searchParams.get("outcome")).toBe("denied");
      expect(url.searchParams.get("resourceKind")).toBe("HibernatePlan");
      expect(url.searchParams.get("namespace")).toBe("staging");
      expect(url.searchParams.get("search")).toBe("web-app");
      expect(url.searchParams.get("from")).toBe("2026-12-24T10:00:00.000Z");
      expect(url.searchParams.get("limit")).toBe("50");
      expect(url.searchParams.get("offset")).toBe("50");
    } finally {
      globalThis.fetch = realFetch;
    }
  });
});
