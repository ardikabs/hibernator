import { describe, expect, it, vi } from "vitest";
import { requestSignOut } from "@/lib/auth/sign-out";

describe("requestSignOut", () => {
  it("posts to the logout route and reports success", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    await expect(requestSignOut(fetchMock)).resolves.toEqual({ ok: true });
    expect(fetchMock).toHaveBeenCalledWith("/api/auth/logout", { method: "POST" });
  });

  it("reports a non-OK response instead of treating the cookie as cleared", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response("boom", { status: 500 }));
    const result = await requestSignOut(fetchMock);
    expect(result.ok).toBe(false);
    expect(!result.ok && result.message).toContain("HTTP 500");
  });

  it("reports a network failure instead of throwing", async () => {
    const fetchMock = vi.fn().mockRejectedValue(new TypeError("Failed to fetch"));
    const result = await requestSignOut(fetchMock);
    expect(result.ok).toBe(false);
    expect(!result.ok && result.message).toMatch(/could not reach the server/i);
  });
});
