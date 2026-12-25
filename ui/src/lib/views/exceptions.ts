import type { ExceptionState, ExceptionType, ScheduleException } from "@/lib/api/types";
import {
  EXCEPTION_REASON_ANNOTATION,
  EXCEPTION_REFERENCE_ANNOTATION,
} from "@/lib/forms/exception-name";

export const HIGH_EXCEPTION_COUNT_THRESHOLD = 3;

export type ExceptionHighlightFilter = "all" | "expiringSoon" | "stale";

export interface ExceptionFilters {
  search: string;
  namespace: string;
  state: ExceptionState | "";
  type: ExceptionType | "";
  highlight: ExceptionHighlightFilter;
}

export const DEFAULT_EXCEPTION_FILTERS: ExceptionFilters = {
  search: "",
  namespace: "",
  state: "",
  type: "",
  highlight: "all",
};

export interface PlanExceptionCount {
  planKey: string;
  namespace: string;
  planName: string;
  total: number;
  activeCount: number;
  exceptionNames: string[];
}

export interface ExceptionOverviewInsights {
  total: number;
  active: number;
  pending: number;
  expired: number;
  detached: number;
  expiringSoon: ScheduleException[];
  stale: ScheduleException[];
  highCountPlans: PlanExceptionCount[];
}

export function getExceptionState(item: ScheduleException): ExceptionState {
  return item.status.state ?? "Pending";
}

export function getExceptionTargetNamespace(item: ScheduleException): string {
  return item.spec.planRef.namespace || item.metadata.namespace;
}

export function getExceptionReason(item: ScheduleException): string {
  return (item.metadata.annotations?.[EXCEPTION_REASON_ANNOTATION] ?? "").trim();
}

export function getExceptionReference(item: ScheduleException): string {
  return (item.metadata.annotations?.[EXCEPTION_REFERENCE_ANNOTATION] ?? "").trim();
}

export function isSafeHttpUrl(value: string): boolean {
  const trimmed = value.trim();
  if (!trimmed || /\s/.test(trimmed) || !/^https?:\/\//i.test(trimmed)) {
    return false;
  }
  try {
    const parsed = new URL(trimmed);
    return (parsed.protocol === "http:" || parsed.protocol === "https:") && Boolean(parsed.hostname);
  } catch {
    return false;
  }
}

export function isStaleException(item: ScheduleException): boolean {
  return item.stale || getExceptionState(item) === "Expired";
}

export function analyzeExceptions(
  items: ScheduleException[],
  highCountThreshold: number = HIGH_EXCEPTION_COUNT_THRESHOLD,
): ExceptionOverviewInsights {
  const expiringSoon: ScheduleException[] = [];
  const stale: ScheduleException[] = [];
  const byPlan = new Map<string, PlanExceptionCount>();

  let active = 0;
  let pending = 0;
  let expired = 0;
  let detached = 0;

  for (const item of items) {
    const state = getExceptionState(item);
    if (state === "Active") {
      active += 1;
    } else if (state === "Pending") {
      pending += 1;
    } else if (state === "Expired") {
      expired += 1;
    } else if (state === "Detached") {
      detached += 1;
    }

    if (item.expiringSoon) {
      expiringSoon.push(item);
    }
    if (isStaleException(item)) {
      stale.push(item);
    }

    const planNamespace = getExceptionTargetNamespace(item);
    const planName = item.spec.planRef.name;
    const planKey = `${planNamespace}/${planName}`;
    const existing = byPlan.get(planKey);
    if (existing) {
      existing.total += 1;
      if (state === "Active") {
        existing.activeCount += 1;
      }
      existing.exceptionNames.push(item.metadata.name);
    } else {
      byPlan.set(planKey, {
        planKey,
        namespace: planNamespace,
        planName,
        total: 1,
        activeCount: state === "Active" ? 1 : 0,
        exceptionNames: [item.metadata.name],
      });
    }
  }

  const highCountPlans = Array.from(byPlan.values())
    .filter((entry) => entry.total >= highCountThreshold)
    .sort((a, b) => b.total - a.total || a.planKey.localeCompare(b.planKey));

  return {
    total: items.length,
    active,
    pending,
    expired,
    detached,
    expiringSoon,
    stale,
    highCountPlans,
  };
}

export function extractExceptionFacets(items: ScheduleException[]): {
  namespaces: string[];
  plans: string[];
} {
  const namespaces = new Set<string>();
  const plans = new Set<string>();

  for (const item of items) {
    if (item.metadata.namespace) {
      namespaces.add(item.metadata.namespace);
    }
    if (item.spec.planRef.name) {
      plans.add(item.spec.planRef.name);
    }
  }

  return {
    namespaces: Array.from(namespaces).sort(),
    plans: Array.from(plans).sort(),
  };
}

export function hasActiveExceptionFilters(filters: ExceptionFilters): boolean {
  return Boolean(
    filters.search.trim() ||
      filters.namespace ||
      filters.state ||
      filters.type ||
      filters.highlight !== "all",
  );
}

export function filterExceptions(
  items: ScheduleException[],
  filters: ExceptionFilters,
): ScheduleException[] {
  const query = filters.search.trim().toLowerCase();

  return items.filter((item) => {
    const state = getExceptionState(item);

    if (filters.namespace && item.metadata.namespace !== filters.namespace) {
      return false;
    }
    if (filters.state && state !== filters.state) {
      return false;
    }
    if (filters.type && item.spec.type !== filters.type) {
      return false;
    }
    if (filters.highlight === "expiringSoon" && !item.expiringSoon) {
      return false;
    }
    if (filters.highlight === "stale" && !isStaleException(item)) {
      return false;
    }

    if (query) {
      const haystacks = [
        item.metadata.name,
        item.metadata.namespace,
        item.spec.planRef.name,
        getExceptionTargetNamespace(item),
        item.spec.type,
        state,
        item.status.message ?? "",
        item.ownership.reference ?? "",
        getExceptionReason(item),
        getExceptionReference(item),
      ];
      if (!haystacks.some((value) => value.toLowerCase().includes(query))) {
        return false;
      }
    }

    return true;
  });
}
