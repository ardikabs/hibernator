import { describe, expect, it } from "vitest";
import type { FleetStreamEvent, Target } from "@/lib/api/types";
import {
  isFleetEventRelevantToPlan,
  planTimelineHref,
  planUpcomingHref,
} from "@/lib/views/plan-detail";

const plan = { namespace: "staging", name: "staging-app" };
const targets: Target[] = [
  {
    name: "db",
    type: "rds",
    connectorRef: { kind: "CloudProvider", name: "aws-staging" },
  },
  {
    name: "cluster",
    type: "eks",
    connectorRef: { kind: "K8SCluster", name: "shared-eks", namespace: "platform" },
  },
];

function event(overrides: Partial<FleetStreamEvent>): FleetStreamEvent {
  return { type: "plan.updated", timestamp: "2026-12-01T10:00:00Z", ...overrides };
}

describe("isFleetEventRelevantToPlan", () => {
  it("ignores a missing event and heartbeats", () => {
    expect(isFleetEventRelevantToPlan(null, plan, targets)).toBe(false);
    expect(isFleetEventRelevantToPlan(event({ type: "heartbeat" }), plan, targets)).toBe(false);
  });

  it("matches plan events for this plan only", () => {
    expect(
      isFleetEventRelevantToPlan(
        event({ type: "plan.updated", namespace: "staging", name: "staging-app" }),
        plan,
        targets,
      ),
    ).toBe(true);
    expect(
      isFleetEventRelevantToPlan(
        event({ type: "plan.deleted", namespace: "staging", name: "staging-app" }),
        plan,
        targets,
      ),
    ).toBe(true);
    expect(
      isFleetEventRelevantToPlan(
        event({ type: "plan.updated", namespace: "staging", name: "other-app" }),
        plan,
        targets,
      ),
    ).toBe(false);
    expect(
      isFleetEventRelevantToPlan(
        event({ type: "plan.updated", namespace: "prod", name: "staging-app" }),
        plan,
        targets,
      ),
    ).toBe(false);
  });

  it("refreshes when an event carries no identity, since it cannot be ruled out", () => {
    expect(isFleetEventRelevantToPlan(event({ type: "plan.updated" }), plan, targets)).toBe(true);
    expect(isFleetEventRelevantToPlan(event({ type: "exception.updated" }), plan, targets)).toBe(true);
    expect(isFleetEventRelevantToPlan(event({ type: "connector.updated" }), plan, targets)).toBe(true);
  });

  it("matches exception events in the plan's namespace", () => {
    expect(
      isFleetEventRelevantToPlan(
        event({ type: "exception.updated", namespace: "staging", name: "freeze" }),
        plan,
        targets,
      ),
    ).toBe(true);
    expect(
      isFleetEventRelevantToPlan(
        event({ type: "exception.deleted", namespace: "prod", name: "freeze" }),
        plan,
        targets,
      ),
    ).toBe(false);
  });

  it("matches connector events only for connectors the plan's targets use", () => {
    expect(
      isFleetEventRelevantToPlan(
        event({
          type: "connector.updated",
          resourceKind: "CloudProvider",
          namespace: "staging",
          name: "aws-staging",
        }),
        plan,
        targets,
      ),
    ).toBe(true);
    expect(
      isFleetEventRelevantToPlan(
        event({
          type: "connector.deleted",
          resourceKind: "K8SCluster",
          namespace: "platform",
          name: "shared-eks",
        }),
        plan,
        targets,
      ),
    ).toBe(true);
    expect(
      isFleetEventRelevantToPlan(
        event({
          type: "connector.updated",
          resourceKind: "K8SCluster",
          namespace: "staging",
          name: "aws-staging",
        }),
        plan,
        targets,
      ),
    ).toBe(false);
    expect(
      isFleetEventRelevantToPlan(
        event({
          type: "connector.updated",
          resourceKind: "CloudProvider",
          namespace: "staging",
          name: "aws-prod",
        }),
        plan,
        targets,
      ),
    ).toBe(false);
  });
});

describe("plan schedule shortcut URLs", () => {
  it("builds pre-filtered timeline and upcoming hrefs with encoded query parameters", () => {
    expect(planTimelineHref({ namespace: "team-a", name: "nightly" })).toBe(
      "/timeline?namespace=team-a&plan=nightly",
    );
    expect(planUpcomingHref({ namespace: "team-a", name: "nightly" })).toBe(
      "/upcoming?namespace=team-a&plan=nightly",
    );
    expect(planTimelineHref({ namespace: "ns/one", name: "plan+1" })).toBe(
      "/timeline?namespace=ns%2Fone&plan=plan%2B1",
    );
    expect(planUpcomingHref({ namespace: "ns/one", name: "plan+1" })).toBe(
      "/upcoming?namespace=ns%2Fone&plan=plan%2B1",
    );
  });
});
