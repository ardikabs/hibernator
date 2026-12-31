import { describe, expect, it } from "vitest";
import { TOKEN_COOKIE_NAME } from "@/lib/auth/cookies";
import { proxyToApiServer } from "@/lib/proxy/upstream";
import type { UpstreamAuth } from "@/lib/proxy/upstream-auth";

// Stands in for the real credentials, which have their own tests in upstream-auth.test.ts.
const allow: UpstreamAuth = async () => ({ ok: true, headers: { authorization: "Bearer sa-token" } });

describe("BFF proxyToApiServer", () => {
  it("rejects path traversal and empty paths with 400", async () => {
    const req = new Request("http://localhost:3000/api/v1/plans/../secrets");
    const resp = await proxyToApiServer(req, ["plans", "..", "secrets"], {
      apiUrl: "http://hibernator-api:8090", upstreamAuth: allow,
    });
    expect(resp.status).toBe(400);

    const encodedTraversal = await proxyToApiServer(req, ["plans", "%2e%2e", "secrets"], {
      apiUrl: "http://hibernator-api:8090", upstreamAuth: allow,
    });
    expect(encodedTraversal.status).toBe(400);

    const empty = await proxyToApiServer(req, [], {
      apiUrl: "http://hibernator-api:8090", upstreamAuth: allow,
    });
    expect(empty.status).toBe(400);
  });

  it("strips cookies and client authorization headers, sending only the credentials upstreamAuth chose", async () => {
    let capturedUrl = "";
    let capturedHeaders: Headers | undefined;
    let capturedMethod = "";

    const fetchMock: typeof fetch = async (input, init) => {
      capturedUrl = String(input);
      capturedMethod = init?.method ?? "";
      capturedHeaders = new Headers(init?.headers);
      return Response.json({ items: [] }, { status: 200 });
    };

    const req = new Request("http://localhost:3000/api/v1/status-board?namespace=team-a&availableNow=true", {
      method: "GET",
      headers: {
        Cookie: `other=val; ${TOKEN_COOKIE_NAME}=signed.jwt.token`,
        Authorization: "Bearer spoofed-client-token",
        Accept: "application/json",
      },
    });

    const resp = await proxyToApiServer(req, ["status-board"], {
      apiUrl: "http://hibernator-api:8090/", upstreamAuth: allow,
      fetchFn: fetchMock,
    });

    expect(resp.status).toBe(200);
    expect(capturedMethod).toBe("GET");
    expect(capturedUrl).toBe("http://hibernator-api:8090/api/v1/status-board?namespace=team-a&availableNow=true");
    expect(capturedHeaders?.get("authorization")).toBe("Bearer sa-token");
    expect(capturedHeaders?.get("cookie")).toBeNull();
    expect(capturedHeaders?.get("accept")).toBe("application/json");
  });

  it("streams SSE responses unbuffered with anti-buffering headers", async () => {
    const stream = new ReadableStream({
      start(controller) {
        controller.enqueue(new TextEncoder().encode("data: {\"type\":\"log\",\"message\":\"ok\"}\n\n"));
        controller.close();
      },
    });

    const fetchMock: typeof fetch = async () =>
      new Response(stream, {
        status: 200,
        headers: {
          "content-type": "text/event-stream; charset=utf-8",
        },
      });

    const req = new Request("http://localhost:3000/api/v1/stream/logs/team-a/my-plan/exec-1", {
      headers: {
        Cookie: `${TOKEN_COOKIE_NAME}=sse.jwt.token`,
        "Last-Event-ID": "42",
      },
    });

    const resp = await proxyToApiServer(req, ["stream", "logs", "team-a", "my-plan", "exec-1"], {
      apiUrl: "http://hibernator-api:8090", upstreamAuth: allow,
      fetchFn: fetchMock,
    });

    expect(resp.status).toBe(200);
    expect(resp.headers.get("content-type")).toContain("text/event-stream");
    expect(resp.headers.get("cache-control")).toBe("no-cache, no-transform");
    expect(resp.headers.get("x-accel-buffering")).toBe("no");
    expect(await resp.text()).toContain("\"message\":\"ok\"");
  });

  it("forwards content-disposition and x-content-type-options headers for export downloads", async () => {
    const fetchMock: typeof fetch = async () =>
      new Response("id,action\naud-1,plan.suspend\n", {
        status: 200,
        headers: {
          "content-type": "text/csv; charset=utf-8",
          "cache-control": "no-store",
          "content-disposition": 'attachment; filename="hibernator-audit-2026-12-31.csv"',
          "x-content-type-options": "nosniff",
        },
      });

    const req = new Request("http://localhost:3000/api/v1/audit/export?format=csv", {
      headers: {
        Cookie: `${TOKEN_COOKIE_NAME}=export.jwt.token`,
      },
    });

    const resp = await proxyToApiServer(req, ["audit", "export"], {
      apiUrl: "http://hibernator-api:8090",
      upstreamAuth: allow,
      fetchFn: fetchMock,
    });

    expect(resp.status).toBe(200);
    expect(resp.headers.get("content-type")).toBe("text/csv; charset=utf-8");
    expect(resp.headers.get("cache-control")).toBe("no-store");
    expect(resp.headers.get("content-disposition")).toBe(
      'attachment; filename="hibernator-audit-2026-12-31.csv"',
    );
    expect(resp.headers.get("x-content-type-options")).toBe("nosniff");
    expect(await resp.text()).toContain("aud-1,plan.suspend");
  });

  it("returns a null body for 204/205/304 even when upstream hands back a stream", async () => {
    for (const status of [204, 205, 304]) {
      // A real Response cannot carry a body with these statuses, so fake one the
      // way a misbehaving fetch implementation or upstream could produce it.
      const fetchMock = (async () =>
        ({
          status,
          statusText: "",
          headers: new Headers({ "content-type": "application/json" }),
          body: new ReadableStream({
            start(controller) {
              controller.close();
            },
          }),
        }) as unknown as Response) as typeof fetch;

      const resp = await proxyToApiServer(
        new Request("http://localhost:3000/api/v1/plans/team-a/db", { method: "DELETE" }),
        ["plans", "team-a", "db"],
        { apiUrl: "http://hibernator-api:8090", upstreamAuth: allow, fetchFn: fetchMock },
      );
      expect(resp.status, `status ${status}`).toBe(status);
      expect(resp.body, `status ${status}`).toBeNull();
    }
  });

  it("passes non-2xx error bodies through unchanged", async () => {
    const payload = { code: "payload_too_large", message: "request body exceeds 1048576 bytes" };
    const fetchMock: typeof fetch = async () => Response.json(payload, { status: 413 });

    const resp = await proxyToApiServer(
      new Request("http://localhost:3000/api/v1/plans", { method: "POST", body: "{}" }),
      ["plans"],
      { apiUrl: "http://hibernator-api:8090", upstreamAuth: allow, fetchFn: fetchMock },
    );
    expect(resp.status).toBe(413);
    expect(resp.headers.get("content-type")).toContain("application/json");
    expect(await resp.json()).toEqual(payload);
  });

  it("returns 499 without calling upstream when the client already went away", async () => {
    let called = false;
    const fetchMock: typeof fetch = async () => {
      called = true;
      return Response.json({}, { status: 200 });
    };
    const controller = new AbortController();
    controller.abort();

    const resp = await proxyToApiServer(
      new Request("http://localhost:3000/api/v1/status-board", { signal: controller.signal }),
      ["status-board"],
      { apiUrl: "http://hibernator-api:8090", upstreamAuth: allow, fetchFn: fetchMock },
    );
    expect(resp.status).toBe(499);
    expect(called).toBe(false);
  });

  it("maps any fetch rejection caused by a client abort to 499, not 502", async () => {
    const controller = new AbortController();
    const fetchMock: typeof fetch = async () => {
      // fetch rejects with signal.reason, which need not be an AbortError DOMException.
      controller.abort(new Error("client disconnected"));
      throw controller.signal.reason;
    };

    const resp = await proxyToApiServer(
      new Request("http://localhost:3000/api/v1/status-board", { signal: controller.signal }),
      ["status-board"],
      { apiUrl: "http://hibernator-api:8090", upstreamAuth: allow, fetchFn: fetchMock },
    );
    expect(resp.status).toBe(499);
  });

  describe("authenticating upstream", () => {
    const apiUrl = "http://hibernator-api:8090";

    it("uses the headers it returns instead of the cookie, and drops client-supplied identity headers", async () => {
      let captured: Headers | undefined;
      const fetchMock: typeof fetch = async (_input, init) => {
        captured = new Headers(init?.headers);
        return Response.json({}, { status: 200 });
      };

      const req = new Request("http://localhost:3000/api/v1/me", {
        headers: {
          Cookie: `${TOKEN_COOKIE_NAME}=session-cookie`,
          Authorization: "Bearer spoofed",
          "X-Hibernator-User": "github:admin",
          "X-Hibernator-Email": "admin@example.com",
          "X-Hibernator-Groups": "role:admin",
        },
      });
      const resp = await proxyToApiServer(req, ["me"], {
        apiUrl,
        fetchFn: fetchMock,
        upstreamAuth: async () => ({
          ok: true,
          headers: { authorization: "Bearer sa-token", "x-hibernator-user": "github:alice" },
        }),
      });

      expect(resp.status).toBe(200);
      expect(captured?.get("authorization")).toBe("Bearer sa-token");
      expect(captured?.get("x-hibernator-user")).toBe("github:alice");
      expect(captured?.get("x-hibernator-email")).toBeNull();
      expect(captured?.get("x-hibernator-groups")).toBeNull();
      expect(captured?.get("cookie")).toBeNull();
    });

    it("hands the session cookie value to upstreamAuth", async () => {
      let seen: string | undefined = "unset";
      await proxyToApiServer(
        new Request("http://localhost:3000/api/v1/me", { headers: { Cookie: `${TOKEN_COOKIE_NAME}=abc` } }),
        ["me"],
        {
          apiUrl,
          fetchFn: async () => Response.json({}),
          upstreamAuth: async (cookie) => {
            seen = cookie;
            return { ok: true, headers: {} };
          },
        },
      );
      expect(seen).toBe("abc");
    });

    it("answers 401 without calling the API when there is no valid session", async () => {
      let called = false;
      const resp = await proxyToApiServer(new Request("http://localhost:3000/api/v1/me"), ["me"], {
        apiUrl,
        fetchFn: async () => {
          called = true;
          return Response.json({});
        },
        upstreamAuth: async () => ({ ok: false }),
      });

      expect(resp.status).toBe(401);
      expect(await resp.json()).toMatchObject({ code: "unauthorized" });
      expect(called).toBe(false);
    });

    it("answers 503 without calling the API when the BFF cannot obtain its own credentials", async () => {
      let called = false;
      const resp = await proxyToApiServer(new Request("http://localhost:3000/api/v1/me"), ["me"], {
        apiUrl,
        fetchFn: async () => {
          called = true;
          return Response.json({});
        },
        upstreamAuth: async () => {
          throw new Error("token file /secret/path unreadable");
        },
      });

      expect(resp.status).toBe(503);
      const body = (await resp.json()) as { code: string; message: string };
      expect(body.code).toBe("bff_unavailable");
      expect(body.message).not.toContain("/secret/path");
      expect(called).toBe(false);
    });
  });
});
