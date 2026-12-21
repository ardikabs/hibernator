import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  createStreamRecovery,
  onRefreshed,
  refreshBounceHref,
  refreshPossible,
  refreshSession,
  resetRefreshClientForTests,
} from "@/lib/auth/refresh-client";

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function setCookieJar(value: string | undefined) {
  if (value === undefined) {
    delete (globalThis as { document?: unknown }).document;
  } else {
    (globalThis as { document?: unknown }).document = { cookie: value };
  }
}

beforeEach(() => {
  resetRefreshClientForTests();
  setCookieJar("hibernator_session_hint=1");
});

afterEach(() => {
  setCookieJar(undefined);
  vi.restoreAllMocks();
});

describe("refreshSession", () => {
  it("posts to the refresh route with the CSRF header and returns the new expiry", async () => {
    const fetchImpl = vi.fn(async () => json(200, { expiresAt: "2026-12-06T10:05:00.000Z" }));
    const result = await refreshSession(fetchImpl as unknown as typeof fetch);

    expect(result).toEqual({ ok: true, expiresAt: new Date("2026-12-06T10:05:00.000Z") });
    expect(fetchImpl).toHaveBeenCalledTimes(1);
    const [url, init] = fetchImpl.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/auth/refresh");
    expect(init.method).toBe("POST");
    expect(init.credentials).toBe("same-origin");
    expect(new Headers(init.headers).get("X-Requested-With")).toBe("hibernator");
  });

  it("shares one request between concurrent callers and allows a new one afterwards", async () => {
    let release: (r: Response) => void = () => {};
    const fetchImpl = vi.fn(
      () => new Promise<Response>((resolve) => {
        release = resolve;
      }),
    );
    const a = refreshSession(fetchImpl as unknown as typeof fetch);
    const b = refreshSession(fetchImpl as unknown as typeof fetch);
    release(json(200, { expiresAt: "2026-12-06T10:05:00.000Z" }));
    const [ra, rb] = await Promise.all([a, b]);

    expect(fetchImpl).toHaveBeenCalledTimes(1);
    expect(ra).toEqual(rb);

    const next = vi.fn(async () => json(200, { expiresAt: "2026-12-06T10:10:00.000Z" }));
    await refreshSession(next as unknown as typeof fetch);
    expect(next).toHaveBeenCalledTimes(1);
  });

  it("reports unauthorized on 401", async () => {
    const fetchImpl = vi.fn(async () => json(401, { code: "unauthorized" }));
    expect(await refreshSession(fetchImpl as unknown as typeof fetch)).toEqual({ ok: false, reason: "unauthorized" });
  });

  it("reports unavailable on 503, on other statuses, on a bad body and on a network error", async () => {
    for (const impl of [
      async () => json(503, { code: "session_store_unavailable" }),
      async () => json(500, {}),
      async () => json(200, { expiresAt: "nope" }),
      async () => new Response("not json", { status: 200 }),
      async () => {
        throw new TypeError("network down");
      },
    ]) {
      resetRefreshClientForTests();
      expect(await refreshSession(impl as unknown as typeof fetch)).toEqual({ ok: false, reason: "unavailable" });
    }
  });

  it("remembers refresh_disabled for the life of the page and stops asking", async () => {
    const fetchImpl = vi.fn(async () => json(404, { code: "refresh_disabled" }));
    expect(await refreshSession(fetchImpl as unknown as typeof fetch)).toEqual({ ok: false, reason: "disabled" });
    expect(await refreshSession(fetchImpl as unknown as typeof fetch)).toEqual({ ok: false, reason: "disabled" });
    expect(fetchImpl).toHaveBeenCalledTimes(1);
    expect(refreshPossible()).toBe(false);
  });

  it("makes no request when the session hint cookie is absent (fixed mode, or signed out)", async () => {
    setCookieJar("other=1");
    const fetchImpl = vi.fn();
    expect(refreshPossible()).toBe(false);
    expect(await refreshSession(fetchImpl as unknown as typeof fetch)).toEqual({ ok: false, reason: "disabled" });
    expect(fetchImpl).not.toHaveBeenCalled();
  });

  it("tells subscribers about each successful refresh and only those", async () => {
    const seen: Date[] = [];
    const off = onRefreshed((expiresAt) => seen.push(expiresAt));
    await refreshSession((async () => json(401, {})) as unknown as typeof fetch);
    expect(seen).toEqual([]);
    await refreshSession((async () => json(200, { expiresAt: "2026-12-06T10:05:00.000Z" })) as unknown as typeof fetch);
    expect(seen).toEqual([new Date("2026-12-06T10:05:00.000Z")]);
    off();
    await refreshSession((async () => json(200, { expiresAt: "2026-12-06T10:10:00.000Z" })) as unknown as typeof fetch);
    expect(seen).toHaveLength(1);
  });
});

describe("refreshBounceHref", () => {
  it("keeps the path and query, encoded", () => {
    expect(refreshBounceHref("/plans/ns/p?tab=logs&x=a b")).toBe(
      "/api/auth/refresh?returnTo=%2Fplans%2Fns%2Fp%3Ftab%3Dlogs%26x%3Da%20b",
    );
  });

  it("prefixes the route and the return page with the sub-path", () => {
    expect(refreshBounceHref("/plans/ns/p", "/hibernator")).toBe(
      "/hibernator/api/auth/refresh?returnTo=%2Fhibernator%2Fplans%2Fns%2Fp",
    );
  });

  it("never leaves the origin", () => {
    for (const hostile of ["//evil.example", "https://evil.example/", "/\\evil.example", "/.//evil.example", "", "javascript:1"]) {
      expect(refreshBounceHref(hostile)).toBe("/api/auth/refresh?returnTo=%2F");
    }
  });
});

describe("createStreamRecovery", () => {
  function setup(result: Awaited<ReturnType<typeof refreshSession>>) {
    const refresh = vi.fn(async () => result);
    const reconnect = vi.fn();
    const giveUp = vi.fn();
    const recovery = createStreamRecovery({ refresh, reconnect, giveUp });
    return { refresh, reconnect, giveUp, recovery };
  }

  it("tries one refresh and one reconnect after a closed stream", async () => {
    const { refresh, reconnect, giveUp, recovery } = setup({ ok: true, expiresAt: new Date() });
    await recovery.closed();
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(reconnect).toHaveBeenCalledTimes(1);
    expect(giveUp).not.toHaveBeenCalled();
  });

  it("gives up without a second attempt when the reconnected stream closes again", async () => {
    const { refresh, reconnect, giveUp, recovery } = setup({ ok: true, expiresAt: new Date() });
    await recovery.closed();
    await recovery.closed();
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(reconnect).toHaveBeenCalledTimes(1);
    expect(giveUp).toHaveBeenCalledTimes(1);
  });

  it("allows a new attempt once a stream has opened again", async () => {
    const { refresh, reconnect, recovery } = setup({ ok: true, expiresAt: new Date() });
    await recovery.closed();
    recovery.opened();
    await recovery.closed();
    expect(refresh).toHaveBeenCalledTimes(2);
    expect(reconnect).toHaveBeenCalledTimes(2);
  });

  it("gives up and does not reconnect when the refresh fails", async () => {
    for (const reason of ["disabled", "unauthorized", "unavailable"] as const) {
      const { reconnect, giveUp, recovery } = setup({ ok: false, reason });
      await recovery.closed();
      expect(reconnect).not.toHaveBeenCalled();
      expect(giveUp).toHaveBeenCalledTimes(1);
    }
  });

  it("does nothing after dispose", async () => {
    const { reconnect, giveUp, recovery } = setup({ ok: true, expiresAt: new Date() });
    const pending = recovery.closed();
    recovery.dispose();
    await pending;
    expect(reconnect).not.toHaveBeenCalled();
    expect(giveUp).not.toHaveBeenCalled();
  });
});
