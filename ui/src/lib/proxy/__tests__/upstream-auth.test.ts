import { describe, expect, it } from "vitest";
import { issueSession, loadSessionConfig } from "@/lib/auth/session";
import { createUpstreamAuth } from "@/lib/proxy/upstream-auth";

const SECRET = "s".repeat(32);
const API_TOKEN = "projected.sa.token";
const tokenReader = { get: async () => API_TOKEN };

describe("createUpstreamAuth", () => {
  const session = loadSessionConfig({ BFF_SESSION_SECRET: SECRET });
  const auth = createUpstreamAuth(session, tokenReader);

  it("sends the ServiceAccount token and names the user in the identity headers", async () => {
    const { token } = await issueSession(
      { subject: "github:alice", email: "alice@example.com", groups: ["org:acme", "team:acme/dev"] },
      session,
    );
    const result = await auth(token);

    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.headers.authorization).toBe(`Bearer ${API_TOKEN}`);
    expect(result.headers["x-hibernator-user"]).toBe("github:alice");
    expect(result.headers["x-hibernator-email"]).toBe("alice@example.com");
    expect(result.headers["x-hibernator-groups"]).toBe("org:acme,team:acme/dev");
  });

  it("never forwards the session cookie itself as the bearer token", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, session);
    const result = await auth(token);
    expect(result.ok && result.headers.authorization).not.toContain(token);
  });

  it("rejects a missing, forged or expired session without touching the API token", async () => {
    let reads = 0;
    const counting = createUpstreamAuth(session, { get: async () => (reads++, API_TOKEN) });
    expect((await counting(undefined)).ok).toBe(false);
    expect((await counting("not-a-jwt")).ok).toBe(false);

    const other = loadSessionConfig({ BFF_SESSION_SECRET: "o".repeat(32) });
    const { token: forged } = await issueSession({ subject: "github:admin", groups: [] }, other);
    expect((await counting(forged)).ok).toBe(false);
    expect(reads).toBe(0);
  });

  it("omits the email header when there is no email", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, session);
    const result = await auth(token);
    expect(result.ok && "x-hibernator-email" in result.headers).toBe(false);
    expect(result.ok && "x-hibernator-groups" in result.headers).toBe(false);
  });

  it("drops groups that cannot be carried safely in a comma-separated header", async () => {
    const { token } = await issueSession(
      { subject: "github:alice", groups: ["org:acme", "team:a,b", "café", "ok:group"] },
      session,
    );
    const result = await auth(token);
    expect(result.ok && result.headers["x-hibernator-groups"]).toBe("ok:group,org:acme");
  });

  it("refuses a session whose subject cannot be carried in a header", async () => {
    const { token } = await issueSession({ subject: "github:rené", groups: [] }, session);
    expect((await auth(token)).ok).toBe(false);
  });

  it("surfaces an unreadable API token as an error, not as an anonymous call", async () => {
    const { token } = await issueSession({ subject: "github:alice", groups: [] }, session);
    const broken = createUpstreamAuth(session, {
      get: async () => {
        throw new Error("token file unreadable");
      },
    });
    await expect(broken(token)).rejects.toThrow(/unreadable/);
  });
});
