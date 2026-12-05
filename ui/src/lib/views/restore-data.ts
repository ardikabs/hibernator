import type { BadgeStatus } from "@/components/status-badge";
import type { ParsedApiError, PlanRestoreResponse, RestoreTarget } from "@/lib/api/types";

export type RestoreTargetStateKey = "live" | "restored" | "notLive" | "unreadable";

export interface RestoreTargetState {
  key: RestoreTargetStateKey;
  label: string;
  badge: BadgeStatus;
  hint: string;
}

/**
 * Names what the saved data means for the next wakeup, in the CLI's terms: live data was
 * captured from running resources, restored data has been used by a wakeup this cycle.
 */
export function describeRestoreTargetState(target: RestoreTarget): RestoreTargetState {
  if (target.error) {
    return {
      key: "unreadable",
      label: "Unreadable",
      badge: "Error",
      hint: `The restore entry could not be read: ${target.error}`,
    };
  }
  if (target.restored) {
    return {
      key: "restored",
      label: "Restored",
      badge: "Completed",
      hint: "A wakeup restored this target. The next hibernation saves fresh state.",
    };
  }
  if (target.isLive) {
    return {
      key: "live",
      label: "Live",
      badge: "Ready",
      hint: "Saved from running resources. The next wakeup restores it.",
    };
  }
  return {
    key: "notLive",
    label: "Not live",
    badge: "Degraded",
    hint: "Saved from resources that were already stopped, or reset when a new hibernation began.",
  };
}

export interface StateField {
  key: string;
  value: string;
}

export interface StateSummary {
  fields: StateField[];
  hiddenCount: number;
}

const MAX_VALUE_LENGTH = 48;

function plural(count: number, noun: string): string {
  return `${count} ${noun}${count === 1 ? "" : "s"}`;
}

function isScalar(value: unknown): boolean {
  return value === null || ["string", "number", "boolean"].includes(typeof value);
}

function formatValue(value: unknown): string {
  if (Array.isArray(value)) {
    return plural(value.length, "item");
  }
  if (value && typeof value === "object") {
    return plural(Object.keys(value).length, "field");
  }
  const text = typeof value === "string" ? value : String(value);
  return text.length > MAX_VALUE_LENGTH ? `${text.slice(0, MAX_VALUE_LENGTH - 1)}…` : text;
}

/**
 * Picks the fields worth showing in a resource row: top-level scalars, which carry the
 * values a wakeup restores (sizes, flags, IDs). When a state has none, nested values are
 * summarized instead. The full state stays available as JSON.
 */
export function summarizeResourceState(state: Record<string, unknown>, maxFields = 4): StateSummary {
  const keys = Object.keys(state).sort();
  const scalars = keys.filter((k) => isScalar(state[k]));
  const chosen = scalars.length > 0 ? scalars : keys;
  const shown = chosen.slice(0, maxFields);
  return {
    fields: shown.map((key) => ({ key, value: formatValue(state[key]) })),
    hiddenCount: keys.length - shown.length,
  };
}

export function formatStateJson(state: Record<string, unknown>): string {
  return JSON.stringify(state, null, 2);
}

export interface RestoreTargetView {
  key: string;
  target: RestoreTarget;
  state: RestoreTargetState;
  resourceCount: number;
  excludedCount: number;
  staleCount: number;
}

export interface RestoreView {
  targets: RestoreTargetView[];
  totalResources: number;
  isEmpty: boolean;
}

export function buildRestoreView(response: PlanRestoreResponse): RestoreView {
  const targets = response.targets.map((target) => ({
    key: target.target,
    target,
    state: describeRestoreTargetState(target),
    resourceCount: target.resources.length,
    excludedCount: target.resources.filter((r) => r.excluded).length,
    staleCount: target.resources.filter((r) => r.staleCount > 0).length,
  }));
  return {
    targets,
    totalResources: targets.reduce((sum, t) => sum + t.resourceCount, 0),
    isEmpty: targets.length === 0,
  };
}

export interface RestoreLoadErrorView {
  title: string;
  message: string;
  retryable: boolean;
}

export function describeRestoreLoadError(
  error: ParsedApiError,
  plan: { namespace: string; name: string },
): RestoreLoadErrorView {
  if (error.status === 403) {
    return {
      title: "Access denied",
      message: `Your role does not grant restore get on ${plan.namespace}/${plan.name}.`,
      retryable: false,
    };
  }
  return {
    title: "Unable to load restore data",
    message: error.message,
    retryable: true,
  };
}
