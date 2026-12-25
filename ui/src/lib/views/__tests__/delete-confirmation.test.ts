import { describe, expect, it } from "vitest";
import type { Connector, HibernatePlan, ScheduleException } from "@/lib/api/types";
import {
  deleteConfirmationMatches,
  describeConnectorDeletion,
  describeExceptionDeletion,
  describePlanDeletion,
  formatDeleteErrorNotice,
  shouldSurfaceDeleteErrorOnPage,
} from "@/lib/views/delete-confirmation";

const plan = (phase: string) =>
  ({ metadata: { name: "nightly", namespace: "team-a" }, spec: {}, status: { phase } }) as unknown as HibernatePlan;

const exception = (state: string) =>
  ({
    metadata: { name: "release-week", namespace: "team-a" },
    spec: { planRef: { name: "nightly" } },
    status: { state },
  }) as unknown as ScheduleException;

describe("deleteConfirmationMatches", () => {
  it("needs the exact name, forgiving surrounding spaces", () => {
    expect(deleteConfirmationMatches("nightly", "nightly")).toBe(true);
    expect(deleteConfirmationMatches("  nightly ", "nightly")).toBe(true);
    expect(deleteConfirmationMatches("Nightly", "nightly")).toBe(false);
    expect(deleteConfirmationMatches("night", "nightly")).toBe(false);
    expect(deleteConfirmationMatches("", "nightly")).toBe(false);
  });
});

describe("describePlanDeletion", () => {
  it("warns that hibernated targets stay hibernated", () => {
    const text = describePlanDeletion(plan("Hibernated")).join(" ");
    expect(text).toMatch(/stay hibernated/);
    expect(text).not.toMatch(/jobs/);
  });

  it("warns that running jobs are stopped while an operation runs", () => {
    expect(describePlanDeletion(plan("Hibernating")).join(" ")).toMatch(/jobs still in progress are stopped/);
  });

  it("keeps an awake plan to the schedule and restore data lines", () => {
    const lines = describePlanDeletion(plan("Active"));
    expect(lines).toHaveLength(2);
    expect(lines[1]).toContain("hibernator-restore-nightly");
  });
});

describe("describeExceptionDeletion", () => {
  it("says an active exception's plan returns to its schedule now", () => {
    expect(describeExceptionDeletion(exception("Active"))[0]).toMatch(/in effect now.*nightly goes back/);
  });

  it("says a finished exception only loses its record", () => {
    expect(describeExceptionDeletion(exception("Expired"))[0]).toMatch(/only removes the record/);
    expect(describeExceptionDeletion(exception("Detached"))[0]).toMatch(/only removes the record/);
  });

  it("says a pending exception never takes effect", () => {
    expect(describeExceptionDeletion(exception("Pending"))[0]).toMatch(/hasn't started yet/);
  });
});

describe("describeConnectorDeletion", () => {
  it("describes CloudProvider deletion and reassures that referenced Secrets stay untouched", () => {
    const cp = {
      kind: "CloudProvider",
      metadata: { name: "aws-prod", namespace: "hibernator-system" },
    } as unknown as Connector;
    const lines = describeConnectorDeletion(cp);
    expect(lines.join(" ")).toContain("CloudProvider aws-prod");
    expect(lines.join(" ")).toContain("hibernator-system");
    expect(lines.join(" ")).toMatch(/Secret.*untouched/i);
  });

  it("describes K8SCluster deletion and reassures that Secrets and CloudProvider stay untouched", () => {
    const cluster = {
      kind: "K8SCluster",
      metadata: { name: "staging-eks", namespace: "team-a" },
    } as unknown as Connector;
    const lines = describeConnectorDeletion(cluster);
    expect(lines.join(" ")).toContain("K8SCluster staging-eks");
    expect(lines.join(" ")).toContain("team-a");
    expect(lines.join(" ")).toMatch(/CloudProvider.*untouched/i);
  });
});

describe("delete error banner policy", () => {
  it("surfaces 403 and 409 on the page banner while keeping transient errors in the dialog", () => {
    expect(shouldSurfaceDeleteErrorOnPage({ status: 403, code: "forbidden", message: "insufficient permissions" })).toBe(true);
    expect(shouldSurfaceDeleteErrorOnPage({ status: 409, code: "gitops_managed", message: "managed by Argo CD" })).toBe(true);
    expect(shouldSurfaceDeleteErrorOnPage({ status: 500, code: "network_error", message: "boom" })).toBe(false);
  });

  it("formats 403 and 409 notices consistently with form error banners", () => {
    expect(
      formatDeleteErrorNotice({ status: 403, code: "forbidden", message: "insufficient permissions" }),
    ).toBe("Error (403): insufficient permissions");
    expect(
      formatDeleteErrorNotice({ status: 409, code: "gitops_managed", message: "managed by Argo CD" }),
    ).toBe("409 Conflict: managed by Argo CD");
  });
});
