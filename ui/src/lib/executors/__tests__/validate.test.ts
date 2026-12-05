import { describe, expect, it } from "vitest";
import type { ApiClient } from "@/lib/api/client";
import { findBlockingParamErrors, validateExecutorParams } from "@/lib/executors/validate";

interface Call {
  path: string;
  init: { params: { path: { type: string } }; body?: unknown };
}

function fakeClient(reply: (call: Call) => unknown): { client: ApiClient; calls: Call[] } {
  const calls: Call[] = [];
  const client = {
    POST: async (path: string, init: Call["init"]) => {
      calls.push({ path, init });
      return reply({ path, init });
    },
  } as unknown as ApiClient;
  return { client, calls };
}

describe("validateExecutorParams", () => {
  it("posts the parameters for the executor type and returns the findings", async () => {
    const { client, calls } = fakeClient(() => ({
      data: { errors: ["clusterName is required"], warnings: [] },
      response: { status: 200 },
    }));
    const outcome = await validateExecutorParams(client, "eks", { nodeGroups: [{ name: "a" }] });
    expect(outcome).toEqual({ status: "done", result: { errors: ["clusterName is required"], warnings: [] } });
    expect(calls[0].path).toBe("/api/v1/executors/{type}/validate");
    expect(calls[0].init.params.path.type).toBe("eks");
    expect(calls[0].init.body).toEqual({ nodeGroups: [{ name: "a" }] });
  });

  it("sends no body for no parameters", async () => {
    const { client, calls } = fakeClient(() => ({ data: { errors: [], warnings: [] }, response: { status: 200 } }));
    await validateExecutorParams(client, "karpenter", {});
    expect(calls[0].init.body).toBeUndefined();
  });

  it("reports the endpoint as unavailable instead of failing", async () => {
    const { client } = fakeClient(() => ({ error: { code: "not_found", message: "executor type \"x\" not found" }, response: { status: 404 } }));
    expect(await validateExecutorParams(client, "x", {})).toEqual({
      status: "unavailable",
      message: 'executor type "x" not found',
    });
    const broken = fakeClient(() => {
      throw new Error("network down");
    });
    expect(await validateExecutorParams(broken.client, "eks", {})).toEqual({ status: "unavailable", message: "network down" });
  });
});

describe("findBlockingParamErrors", () => {
  it("lists errors per item and ignores warnings and unavailable checks", async () => {
    const { client } = fakeClient(({ init }) => {
      switch (init.params.path.type) {
        case "eks":
          return { data: { errors: ["clusterName is required"], warnings: [] }, response: { status: 200 } };
        case "rds":
          return { data: { errors: [], warnings: ["unknown parameter"] }, response: { status: 200 } };
        default:
          return { error: { message: "down" }, response: { status: 503 } };
      }
    });
    const message = await findBlockingParamErrors(client, [
      { subject: 'Target "a"', type: "eks", params: {} },
      { subject: 'Target "b"', type: "rds", params: { x: 1 } },
      { subject: 'Target "c"', type: "other", params: {} },
    ]);
    expect(message).toBe('Target "a" parameters: clusterName is required');
    expect(
      await findBlockingParamErrors(client, [{ subject: 'Target "b"', type: "rds", params: {} }]),
    ).toBeUndefined();
  });
});
