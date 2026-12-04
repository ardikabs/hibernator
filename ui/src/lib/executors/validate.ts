import type { ApiClient } from "@/lib/api/client";
import type { ExecutorValidationResult } from "@/lib/api/types";
import type { JsonObject } from "@/lib/params/schema";

export type ValidationOutcome =
  | { status: "done"; result: ExecutorValidationResult }
  /** The endpoint could not answer; the API decides on save. */
  | { status: "unavailable"; message: string };

/**
 * Checks parameters with the same validators the admission webhook runs. No parameters are sent
 * as an empty body, which the API treats like a target without `parameters`.
 */
export async function validateExecutorParams(
  client: ApiClient,
  type: string,
  params: JsonObject,
  signal?: AbortSignal,
): Promise<ValidationOutcome> {
  try {
    const { data, error, response } = await client.POST("/api/v1/executors/{type}/validate", {
      params: { path: { type } },
      body: Object.keys(params).length > 0 ? params : undefined,
      signal,
    });
    if (data) {
      return { status: "done", result: { errors: data.errors ?? [], warnings: data.warnings ?? [] } };
    }
    const message =
      error && typeof error === "object" && "message" in error && typeof error.message === "string"
        ? error.message
        : `HTTP ${response.status}`;
    return { status: "unavailable", message };
  } catch (err) {
    if (signal?.aborted) {
      throw err;
    }
    return { status: "unavailable", message: err instanceof Error ? err.message : "request failed" };
  }
}

export interface ParamsToCheck {
  /** How the target or override is named in messages, e.g. `Target "db"`. */
  subject: string;
  type: string;
  params: JsonObject;
}

/**
 * Checks each item's parameters before saving. Returns a message listing every error, or
 * undefined when there are none or the checks couldn't run (the API still validates on save).
 * Warnings never block.
 */
export async function findBlockingParamErrors(
  client: ApiClient,
  items: readonly ParamsToCheck[],
): Promise<string | undefined> {
  const outcomes = await Promise.all(items.map((item) => validateExecutorParams(client, item.type, item.params)));
  const problems: string[] = [];
  outcomes.forEach((outcome, i) => {
    if (outcome.status === "done" && outcome.result.errors.length > 0) {
      problems.push(`${items[i].subject} parameters: ${outcome.result.errors.join("; ")}`);
    }
  });
  return problems.length > 0 ? problems.join(" ") : undefined;
}
