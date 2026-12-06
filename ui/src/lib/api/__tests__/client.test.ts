import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import createClient from "openapi-fetch";
import { createRefreshMiddleware } from "@/lib/api/client";
import type { paths } from "@/lib/api/schema";
import { resetRefreshClientForTests, type RefreshResult } from "@/lib/auth/refresh-client";

const OK: RefreshResult = { ok: true, expiresAt: new Date("2026-12-06T10:05:00.000Z") };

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
