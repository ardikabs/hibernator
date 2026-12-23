import type { FleetStreamEvent, Target } from "@/lib/api/types";

export interface PlanIdentity {
  namespace: string;
  name: string;
}

/** Builds a Timeline URL pre-filtered to a single HibernatePlan. */
export function planTimelineHref(plan: PlanIdentity): string {
  const params = new URLSearchParams({
    namespace: plan.namespace,
    plan: plan.name,
  });
  return `/timeline?${params.toString()}`;
}

/** Builds an Upcoming Events URL pre-filtered to a single HibernatePlan. */
export function planUpcomingHref(plan: PlanIdentity): string {
  const params = new URLSearchParams({
    namespace: plan.namespace,
    plan: plan.name,
  });
  return `/upcoming?${params.toString()}`;
}

/**
 * Decides whether a fleet SSE event can change what the plan detail page shows.
 * An event without the identity fields needed to rule it out counts as relevant,
 * so a stale page is never the outcome of missing data.
 */
export function isFleetEventRelevantToPlan(
  event: FleetStreamEvent | null,
  plan: PlanIdentity,
  targets: readonly Target[] = [],
): boolean {
  if (!event) {
    return false;
  }

  switch (event.type) {
    case "plan.updated":
    case "plan.deleted":
      if (!event.namespace || !event.name) {
        return true;
      }
      return event.namespace === plan.namespace && event.name === plan.name;

    // The webhook only admits exceptions in the plan's own namespace; they feed
    // the referenced-exceptions list and wakeup readiness.
    case "exception.updated":
    case "exception.deleted":
      if (!event.namespace) {
        return true;
      }
      return event.namespace === plan.namespace;

    // Connector health feeds wakeup readiness for the targets that use it.
    case "connector.updated":
    case "connector.deleted":
      if (!event.namespace || !event.name) {
        return true;
      }
      return targets.some(
        ({ connectorRef }) =>
          connectorRef.name === event.name &&
          (connectorRef.namespace || plan.namespace) === event.namespace &&
          (!event.resourceKind || connectorRef.kind === event.resourceKind),
      );

    default:
      return false;
  }
}
