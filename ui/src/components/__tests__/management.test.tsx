import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

// Next.js uses automatic JSX runtime while Vitest's esbuild transform defaults to classic React.createElement.
(globalThis as unknown as { React: typeof React }).React = React;
import type {
  CreateExceptionRequest,
  CreatePlanRequest,
  HibernatePlan,
  OwnershipInfo,
  PlanReadiness,
  ScheduleException,
} from "@/lib/api/types";
import {
  exportHibernatePlanYaml,
  exportScheduleExceptionsYaml,
  exportScheduleExceptionYaml,
} from "@/lib/yaml/export";
import {
  buildTargetOverrides,
  ExceptionForm,
  matchesPlanFilter,
  resolveBulkPlanTimezones,
  validateExceptionName,
  withExecutionOverride,
} from "../exception-form";
import {
  EXCEPTION_REASON_ANNOTATION,
  EXCEPTION_REFERENCE_ANNOTATION,
} from "@/lib/forms/exception-name";
import { buildExecutionStages } from "../plan-dag-view";
import { PlanForm } from "../plan-form";
import { ReadinessPanel } from "../readiness-panel";

function makePlan(overrides: Partial<HibernatePlan> = {}): HibernatePlan {
  return {
    metadata: {
      name: "staging-app",
      namespace: "staging",
      labels: {
        env: "staging",
        team: "platform",
      },
      resourceVersion: "12345",
      generation: 3,
      createdAt: "2026-11-28T10:00:00Z",
    },
    spec: {
      schedule: {
        timezone: "Asia/Jakarta",
        offHours: [
          {
            start: "20:00",
            end: "08:00",
            daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI"],
          },
        ],
      },
      execution: {
        strategy: {
          type: "Sequential",
        },
      },
      behavior: {
        mode: "Strict",
        retries: 2,
      },
      targets: [
        {
          name: "app-eks",
          type: "eks",
          connectorRef: { kind: "CloudProvider", name: "aws-staging" },
        },
        {
          name: "app-rds",
          type: "rds",
          connectorRef: { kind: "CloudProvider", name: "aws-staging" },
        },
        {
          name: "app-cache",
          type: "ec2",
          connectorRef: { kind: "CloudProvider", name: "aws-staging" },
        },
      ],
    },
    status: {
      phase: "Hibernated",
      executions: [
        {
          target: "app-eks",
          executor: "eks",
          state: "Completed",
          attempts: 1,
        },
      ],
    },
    ownership: {
      source: "hibernator",
      editable: true,
      reason: "Managed by Hibernator UI/API",
    },
    readiness: {
      status: "Ready",
      summary: "All 3 targets have fresh restore data.",
      targets: [],
    },
    ...overrides,
  };
}

function makeException(ownership: OwnershipInfo): ScheduleException {
  return {
    metadata: {
      name: "release-freeze",
      namespace: "staging",
      resourceVersion: "42",
    },
    spec: {
      planRef: {
        name: "staging-app",
        namespace: "staging",
      },
      type: "awake",
      validFrom: "2026-12-01T00:00:00Z",
      validUntil: "2026-12-03T00:00:00Z",
      leadTime: "30m",
      windows: [
        {
          start: "00:00",
          end: "23:59",
          daysOfWeek: ["MON", "TUE", "WED"],
        },
      ],
    },
    status: {
      state: "Active",
    },
    ownership,
    expiringSoon: false,
    stale: false,
  };
}

describe("F5 ReadinessPanel", () => {
  it("renders Ready status with Ready to wake label and live capture metadata", () => {
    const readiness: PlanReadiness = {
      status: "Ready",
      summary: "All 2 targets have valid live restore data.",
      targets: [
        {
          target: "app-eks",
          executor: "eks",
          hasRestoreData: true,
          isLive: true,
          resourceCount: 4,
          capturedAt: "2026-11-30T13:00:00Z",
          cycleId: "cycle-20261130",
          status: "Ready",
        },
      ],
    };

    const html = renderToStaticMarkup(
      React.createElement(ReadinessPanel, {
        readiness,
        planTimezone: "UTC",
      }),
    );

    expect(html).toContain("Ready to wake");
    expect(html).toContain("All 2 targets have valid live restore data.");
    expect(html).toContain("app-eks");
    expect(html).toContain("Live capture");
    expect(html).toContain("cycle-20261130");
  });

  it("renders Degraded status with excludedKeys and staleKeys callouts", () => {
    const readiness: PlanReadiness = {
      status: "Degraded",
      summary: "1 of 2 targets has degraded restore data.",
      targets: [
        {
          target: "app-rds",
          executor: "rds",
          hasRestoreData: true,
          isLive: false,
          resourceCount: 2,
          excludedKeys: ["read-replica-2"],
          staleKeys: ["primary-instance"],
          status: "Degraded",
          message: "Restore ConfigMap predates current cycle.",
        },
      ],
    };

    const html = renderToStaticMarkup(
      React.createElement(ReadinessPanel, {
        readiness,
        planTimezone: "UTC",
      }),
    );

    expect(html).toContain("Degraded");
    expect(html).toContain("Stale or static");
    expect(html).toContain("Excluded keys (1): read-replica-2");
    expect(html).toContain("Stale keys (1): primary-instance");
    expect(html).toContain("Restore ConfigMap predates current cycle.");
  });

  it("renders Unknown status when restore data is missing", () => {
    const readiness: PlanReadiness = {
      status: "Unknown",
      summary: "Restore data has not been captured yet.",
      targets: [
        {
          target: "app-cache",
          executor: "ec2",
          hasRestoreData: false,
          isLive: false,
          resourceCount: 0,
          status: "Unknown",
          message: "No restore ConfigMap found.",
        },
      ],
    };

    const html = renderToStaticMarkup(
      React.createElement(ReadinessPanel, {
        readiness,
        planTimezone: "UTC",
      }),
    );

    expect(html).toContain("Unknown");
    expect(html).toContain("No restore ConfigMap found.");
    expect(html).toContain(">No<");
  });

  it("renders Restored status with Consumed (restored) capture quality and no degraded warning banner", () => {
    const readiness: PlanReadiness = {
      status: "Restored",
      summary: "all 1 target(s) restored; fresh restore data captured on next hibernation",
      targets: [
        {
          target: "app-rds",
          executor: "rds",
          hasRestoreData: true,
          isLive: false,
          resourceCount: 2,
          status: "Restored",
          message: "restore data consumed by previous wakeup; fresh state will be captured on next hibernation",
        },
      ],
    };

    const html = renderToStaticMarkup(
      React.createElement(ReadinessPanel, {
        readiness,
        planTimezone: "UTC",
      }),
    );

    expect(html).toContain("Restored");
    expect(html).toContain("Consumed (restored)");
    expect(html).not.toContain("Stale or static");
    expect(html).not.toContain("banner--warning");
  });
});

describe("D10 GitOps ownership gating in PlanForm and ExceptionForm", () => {
  it("disables submit and displays GitOps banner for Argo CD managed HibernatePlan", () => {
    const argoPlan = makePlan({
      ownership: {
        source: "gitops",
        tool: "argocd",
        reference: "argocd/platform-staging",
        editable: false,
        reason: "Managed by Argo CD application platform-staging.",
      },
    });

    const html = renderToStaticMarkup(
      React.createElement(PlanForm, { mode: "edit", initialPlan: argoPlan }),
    );

    expect(html).toContain('data-gitops-readonly="true"');
    expect(html).toContain("Argo CD");
    expect(html).toContain("argocd/platform-staging");
    expect(html).toContain("Create ScheduleException for this plan");
    expect(html).toMatch(/<button[^>]*type="submit"[^>]*disabled=""[^>]*>Save HibernatePlan<\/button>/);
  });

  it("disables submit and displays GitOps banner for Flux managed HibernatePlan", () => {
    const fluxPlan = makePlan({
      ownership: {
        source: "gitops",
        tool: "flux",
        reference: "flux-system/staging-kustomization",
        editable: false,
        reason: "Managed by Flux kustomization staging-kustomization.",
      },
    });

    const html = renderToStaticMarkup(
      React.createElement(PlanForm, { mode: "edit", initialPlan: fluxPlan }),
    );

    expect(html).toContain('data-gitops-readonly="true"');
    expect(html).toContain("Flux");
    expect(html).toContain("flux-system/staging-kustomization");
    expect(html).toMatch(/<button[^>]*type="submit"[^>]*disabled=""[^>]*>Save HibernatePlan<\/button>/);
  });

  it("keeps submit enabled for hibernator and naked HibernatePlans", () => {
    for (const ownership of [
      {
        source: "hibernator" as const,
        editable: true,
        reason: "Managed by Hibernator",
      },
      {
        source: "naked" as const,
        editable: true,
        reason: "Created directly via kubectl",
      },
    ]) {
      const plan = makePlan({ ownership });
      const html = renderToStaticMarkup(
        React.createElement(PlanForm, { mode: "edit", initialPlan: plan }),
      );

      expect(html).not.toContain('data-gitops-readonly="true"');
      expect(html).toMatch(/<button[^>]*type="submit"[^>]*>Save HibernatePlan<\/button>/);
      expect(html).not.toMatch(/<button[^>]*type="submit"[^>]*disabled=""[^>]*>Save HibernatePlan<\/button>/);
    }
  });

  it("gates ExceptionForm for GitOps managed exceptions and allows hibernator/naked edits", () => {
    const gitopsEx = makeException({
      source: "gitops",
      tool: "argocd",
      reference: "argocd/exceptions-app",
      editable: false,
      reason: "Managed by Argo CD.",
    });

    const readOnlyHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, { mode: "edit", initialException: gitopsEx }),
    );
    expect(readOnlyHtml).toContain('data-gitops-readonly="true"');
    expect(readOnlyHtml).toContain("Argo CD");
    expect(readOnlyHtml).toMatch(
      /<button[^>]*type="submit"[^>]*disabled=""[^>]*>Save ScheduleException<\/button>/,
    );

    const editableEx = makeException({
      source: "hibernator",
      editable: true,
      reason: "Managed by Hibernator.",
    });
    const editableHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, { mode: "edit", initialException: editableEx }),
    );
    expect(editableHtml).not.toContain('data-gitops-readonly="true"');
    expect(editableHtml).not.toMatch(
      /<button[^>]*type="submit"[^>]*disabled=""[^>]*>Save ScheduleException<\/button>/,
    );
  });
});

describe("ExceptionForm executionOverride preservation", () => {
  const override = {
    strategy: { type: "Parallel" as const, maxConcurrency: 2 },
  };
  const editable: OwnershipInfo = { source: "naked", editable: true, reason: "naked" };

  it("keeps executionOverride in the saved spec unless the type is awake or deprecated suspend", () => {
    const spec = makeException(editable).spec;
    expect(withExecutionOverride({ ...spec, type: "replace" }, override).executionOverride).toEqual(
      override,
    );
    expect(
      withExecutionOverride({ ...spec, type: "awake" }, override).executionOverride,
    ).toBeUndefined();
    expect(
      withExecutionOverride({ ...spec, type: "suspend" }, override).executionOverride,
    ).toBeUndefined();
    expect(withExecutionOverride({ ...spec, type: "replace" }, undefined)).not.toHaveProperty(
      "executionOverride",
    );
  });

  it("tells the user the override is kept, or warns when awake/suspend will drop it", () => {
    const base = makeException(editable);
    const replaceHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, {
        mode: "edit",
        initialException: { ...base, spec: { ...base.spec, type: "replace", executionOverride: override } },
      }),
    );
    expect(replaceHtml).toContain('data-execution-override-preserved="true"');
    expect(replaceHtml).not.toContain('data-execution-override-dropped="true"');

    const awakeHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, {
        mode: "edit",
        initialException: { ...base, spec: { ...base.spec, type: "awake", executionOverride: override } },
      }),
    );
    expect(awakeHtml).toContain('data-execution-override-dropped="true"');
    expect(awakeHtml).not.toContain('data-deprecated-suspend="true"');

    const suspendHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, {
        mode: "edit",
        initialException: { ...base, spec: { ...base.spec, type: "suspend", executionOverride: override } },
      }),
    );
    expect(suspendHtml).toContain('data-execution-override-dropped="true"');
    expect(suspendHtml).toContain('data-deprecated-suspend="true"');

    const plainHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, { mode: "edit", initialException: base }),
    );
    expect(plainHtml).not.toContain("data-execution-override-");
    expect(plainHtml).not.toContain("data-deprecated-suspend=");
    expect(plainHtml).not.toContain('value="extend"');
    expect(plainHtml).not.toContain('value="suspend"');
  });

  it("defaults new exceptions to awake without extend or deprecated suspend options", () => {
    const createHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, { mode: "create" }),
    );
    expect(createHtml).toContain('value="awake"');
    expect(createHtml).toContain('value="replace"');
    expect(createHtml).not.toContain('value="extend"');
    expect(createHtml).not.toContain('value="suspend"');
  });
});

describe("ExceptionForm leadTime applicability", () => {
  const editable: OwnershipInfo = { source: "naked", editable: true, reason: "naked" };

  function renderLeadTimeInput(type: "awake" | "suspend" | "replace"): string {
    const base = makeException(editable);
    const html = renderToStaticMarkup(
      React.createElement(ExceptionForm, {
        mode: "edit",
        initialException: { ...base, spec: { ...base.spec, type } },
      }),
    );
    const match = html.match(/<input[^>]*data-lead-time-input="true"[^>]*>/);
    expect(match).not.toBeNull();
    return match![0];
  }

  it("enables leadTime for awake and deprecated suspend exceptions only", () => {
    expect(renderLeadTimeInput("awake")).not.toContain("disabled");
    expect(renderLeadTimeInput("suspend")).not.toContain("disabled");
    expect(renderLeadTimeInput("replace")).toContain("disabled");
  });
});

describe("ExceptionForm disabled target override handling", () => {
  const editable: OwnershipInfo = { source: "naked", editable: true, reason: "naked" };

  it("omits parameters for disabled target overrides even if draft text is blank or invalid", () => {
    const result = buildTargetOverrides([
      { targetName: "app-eks", disabled: true, parametersJson: "" },
      { targetName: "app-ec2", disabled: true, parametersJson: "{ invalid json" },
      { targetName: "app-rds", disabled: true, parametersJson: '{"selector":{"includeAll":true}}' },
    ]);
    expect(result).toEqual({
      overrides: [
        { targetName: "app-eks", disabled: true },
        { targetName: "app-ec2", disabled: true },
        { targetName: "app-rds", disabled: true },
      ],
    });
  });

  it("keeps optional behavior for enabled target overrides and validates JSON", () => {
    expect(
      buildTargetOverrides([
        { targetName: "app-rds", disabled: false, parametersJson: "" },
        { targetName: "app-ec2", disabled: false, parametersJson: '{"awaitCompletion":{"enabled":true}}' },
      ]),
    ).toEqual({
      overrides: [
        { targetName: "app-rds" },
        { targetName: "app-ec2", parameters: { awaitCompletion: { enabled: true } } },
      ],
    });

    expect(
      buildTargetOverrides([{ targetName: "app-ec2", disabled: false, parametersJson: "{ bad" }]),
    ).toHaveProperty("error");
  });

  it("hides Override Parameters editor when a target override is disabled", () => {
    const base = makeException(editable);
    const disabledHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, {
        mode: "edit",
        initialException: {
          ...base,
          spec: {
            ...base.spec,
            targetOverrides: [{ targetName: "app-eks", disabled: true }],
          },
        },
      }),
    );
    expect(disabledHtml).toContain('data-override-params-disabled="true"');
    expect(disabledHtml).toContain("Parameters are ignored while this target is disabled.");
    expect(disabledHtml).not.toContain("Override Parameters");

    const enabledHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, {
        mode: "edit",
        initialException: {
          ...base,
          spec: {
            ...base.spec,
            targetOverrides: [{ targetName: "app-rds" }],
          },
        },
      }),
    );
    expect(enabledHtml).not.toContain('data-override-params-disabled="true"');
    expect(enabledHtml).toContain("Override Parameters");
  });
});

describe("F4 buildExecutionStages", () => {
  it("groups Staged plans according to strategy.stages", () => {
    const plan = makePlan({
      spec: {
        ...makePlan().spec,
        execution: {
          strategy: {
            type: "Staged",
            stages: [
              { name: "compute", parallel: true, targets: ["app-eks", "app-cache"] },
              { name: "databases", parallel: false, targets: ["app-rds"] },
            ],
          },
        },
      },
    });

    const stages = buildExecutionStages(plan);
    expect(stages).toHaveLength(2);
    expect(stages[0].name).toBe("compute");
    expect(stages[0].parallel).toBe(true);
    expect(stages[0].nodes.map((n) => n.target.name)).toEqual(["app-eks", "app-cache"]);
    expect(stages[1].name).toBe("databases");
    expect(stages[1].parallel).toBe(false);
    expect(stages[1].nodes.map((n) => n.target.name)).toEqual(["app-rds"]);
  });

  it("computes topological levels for DAG plans from dependencies", () => {
    const plan = makePlan({
      spec: {
        ...makePlan().spec,
        execution: {
          strategy: {
            type: "DAG",
            dependencies: [
              { from: "app-eks", to: "app-rds" },
              { from: "app-cache", to: "app-rds" },
            ],
          },
        },
      },
    });

    const stages = buildExecutionStages(plan);
    expect(stages).toHaveLength(2);
    expect(stages[0].name).toBe("Level 1");
    expect(stages[0].nodes.map((n) => n.target.name)).toEqual(["app-eks", "app-cache"]);
    expect(stages[1].name).toBe("Level 2");
    expect(stages[1].nodes.map((n) => n.target.name)).toEqual(["app-rds"]);
    expect(stages[1].nodes[0].dependencies).toEqual(["app-eks", "app-cache"]);
  });

  it("creates one stage per target in order for Sequential plans", () => {
    const plan = makePlan();
    const stages = buildExecutionStages(plan);
    expect(stages).toHaveLength(3);
    expect(stages.map((s) => s.nodes[0].target.name)).toEqual([
      "app-eks",
      "app-rds",
      "app-cache",
    ]);
    expect(stages.every((s) => s.parallel === false)).toBe(true);
  });

  it("places all targets in a single stage for Parallel plans", () => {
    const plan = makePlan({
      spec: {
        ...makePlan().spec,
        execution: {
          strategy: {
            type: "Parallel",
            maxConcurrency: 2,
          },
        },
      },
    });

    const stages = buildExecutionStages(plan);
    expect(stages).toHaveLength(1);
    expect(stages[0].parallel).toBe(true);
    expect(stages[0].maxConcurrency).toBe(2);
    expect(stages[0].nodes.map((n) => n.target.name)).toEqual([
      "app-eks",
      "app-rds",
      "app-cache",
    ]);
  });
});

describe("GitOps YAML export utilities", () => {
  it("returns API-provided yaml verbatim when present on HibernatePlan", () => {
    const rawYaml = "apiVersion: hibernator.ardikabs.com/v1alpha1\nkind: HibernatePlan\nmetadata:\n  name: custom\n";
    const plan = makePlan({ yaml: rawYaml });
    expect(exportHibernatePlanYaml(plan)).toBe(rawYaml);
  });

  it("serializes a clean HibernatePlan CRD manifest without status or runtime metadata", () => {
    const req: CreatePlanRequest = {
      metadata: {
        name: "dev-cluster",
        namespace: "dev",
        labels: { team: "core", env: "dev" },
      },
      spec: makePlan().spec,
    };

    const yaml = exportHibernatePlanYaml(req);
    expect(yaml).toContain("apiVersion: hibernator.ardikabs.com/v1alpha1");
    expect(yaml).toContain("kind: HibernatePlan");
    expect(yaml).toContain("name: dev-cluster");
    expect(yaml).toContain("namespace: dev");
    expect(yaml).toContain('start: "20:00"');
    expect(yaml).toContain('end: "08:00"');
    expect(yaml).not.toContain("status:");
    expect(yaml).not.toContain("resourceVersion:");
  });

  it("returns API-provided yaml verbatim for ScheduleException and serializes clean CRD otherwise", () => {
    const rawYaml = "apiVersion: hibernator.ardikabs.com/v1alpha1\nkind: ScheduleException\nmetadata:\n  name: server-yaml\n";
    const exWithYaml: ScheduleException = {
      ...makeException({ source: "hibernator", editable: true, reason: "UI" }),
      yaml: rawYaml,
    };
    expect(exportScheduleExceptionYaml(exWithYaml)).toBe(rawYaml);

    const createReq: CreateExceptionRequest = {
      metadata: {
        name: "demo-freeze",
        namespace: "staging",
      },
      spec: exWithYaml.spec,
    };
    const yaml = exportScheduleExceptionYaml(createReq);
    expect(yaml).toContain("apiVersion: hibernator.ardikabs.com/v1alpha1");
    expect(yaml).toContain("kind: ScheduleException");
    expect(yaml).toContain("name: demo-freeze");
    expect(yaml).toContain("type: awake");
    expect(yaml).toContain('validFrom: "2026-12-01T00:00:00Z"');
    expect(yaml).not.toContain("status:");
  });

  it("serializes multiple ScheduleExceptions as multi-document YAML separated by ---", () => {
    const baseSpec = makeException({ source: "hibernator", editable: true, reason: "UI" }).spec;
    const req1: CreateExceptionRequest = {
      metadata: {
        name: "exception-20261225-aa11",
        namespace: "team-a",
        annotations: {
          [EXCEPTION_REASON_ANNOTATION]: "Release freeze",
          [EXCEPTION_REFERENCE_ANNOTATION]: "https://slack.example/archives/C1/p1",
        },
      },
      spec: { ...baseSpec, planRef: { name: "plan-a", namespace: "team-a" } },
    };
    const req2: CreateExceptionRequest = {
      metadata: {
        name: "exception-20261225-bb22",
        namespace: "team-b",
      },
      spec: { ...baseSpec, planRef: { name: "plan-b", namespace: "team-b" } },
    };

    expect(exportScheduleExceptionsYaml([])).toBe("");
    const multi = exportScheduleExceptionsYaml([req1, req2]);
    const docs = multi.split("\n---\n");
    expect(docs).toHaveLength(2);
    expect(docs[0]).toContain("name: exception-20261225-aa11");
    expect(docs[0]).toContain("hibernator.ardikabs.com/purpose");
    expect(docs[0]).toContain("hibernator.ardikabs.com/reference");
    expect(docs[1]).toContain("name: exception-20261225-bb22");
    expect(docs[1]).toContain("namespace: team-b");
  });
});

describe("ExceptionForm bulk plan selection, timezones, and reason/reference fields", () => {
  it("filters plans by namespace, name, and exact key=value labels", () => {
    const planA = makePlan({
      metadata: {
        name: "staging-api",
        namespace: "team-a",
        labels: { env: "staging", team: "payments", "meta/tag": "a=b" },
      },
    });
    const planB = makePlan({
      metadata: {
        name: "dev-worker",
        namespace: "team-b",
        labels: { env: "production", myenv: "prod", team: "core" },
      },
    });

    expect(matchesPlanFilter(planA, "", "")).toBe(true);
    expect(matchesPlanFilter(planA, "team-a", "")).toBe(true);
    expect(matchesPlanFilter(planA, "team-b", "")).toBe(false);
    expect(matchesPlanFilter(planA, "", "env=staging")).toBe(true);
    expect(matchesPlanFilter(planA, "", "env=staging team=payments")).toBe(true);
    expect(matchesPlanFilter(planA, "", "env=dev")).toBe(false);
    expect(matchesPlanFilter(planB, "", "team-b/dev")).toBe(true);

    // Exact key and value matching on key=value tokens (no accidental substring matches).
    expect(matchesPlanFilter(planB, "", "env=prod")).toBe(false);
    expect(matchesPlanFilter(planB, "", "env=production")).toBe(true);
    expect(matchesPlanFilter(planB, "", "myenv=prod")).toBe(true);
    // Trailing "=" matches any plan with that exact label key.
    expect(matchesPlanFilter(planA, "", "env=")).toBe(true);
    expect(matchesPlanFilter(planA, "", "missing=")).toBe(false);
    // Bare "=" or empty key is ignored.
    expect(matchesPlanFilter(planA, "", "=")).toBe(true);
    expect(matchesPlanFilter(planA, "", "=staging")).toBe(true);
    // Splits at first "=" so values containing "=" still match exactly.
    expect(matchesPlanFilter(planA, "", "meta/tag=a=b")).toBe(true);
    expect(matchesPlanFilter(planA, "", "meta/tag=a")).toBe(false);
  });

  it("detects shared vs mixed and invalid/missing plan timezones for bulk selection", () => {
    const jkt1 = makePlan({ spec: { ...makePlan().spec, schedule: { ...makePlan().spec.schedule, timezone: "Asia/Jakarta" } } });
    const jkt2 = makePlan({ spec: { ...makePlan().spec, schedule: { ...makePlan().spec.schedule, timezone: "Asia/Jakarta" } } });
    const utc = makePlan({ spec: { ...makePlan().spec, schedule: { ...makePlan().spec.schedule, timezone: "UTC" } } });
    const invalidTz = makePlan({ spec: { ...makePlan().spec, schedule: { ...makePlan().spec.schedule, timezone: "Mars/Phobos" } } });
    const missingTz = makePlan({ spec: { ...makePlan().spec, schedule: { ...makePlan().spec.schedule, timezone: "" } } });

    expect(resolveBulkPlanTimezones([jkt1, jkt2])).toEqual({
      sharedTimezone: "Asia/Jakarta",
      distinctTimezones: ["Asia/Jakarta"],
      isMultiTimezone: false,
    });

    expect(resolveBulkPlanTimezones([jkt1, utc])).toEqual({
      sharedTimezone: undefined,
      distinctTimezones: ["Asia/Jakarta", "UTC"],
      isMultiTimezone: true,
    });

    // Any invalid or missing timezone alongside valid ones must never assume another plan's timezone.
    expect(resolveBulkPlanTimezones([jkt1, invalidTz])).toEqual({
      sharedTimezone: undefined,
      distinctTimezones: ["Asia/Jakarta"],
      isMultiTimezone: false,
    });

    expect(resolveBulkPlanTimezones([jkt1, missingTz])).toEqual({
      sharedTimezone: undefined,
      distinctTimezones: ["Asia/Jakarta"],
      isMultiTimezone: false,
    });
  });

  it("validates literal DNS-1123 exception names for single-plan creation", () => {
    expect(validateExceptionName("holiday-override")).toBeUndefined();
    expect(validateExceptionName("exception-20261225-ab12")).toBeUndefined();
    expect(validateExceptionName("release.2026-q4")).toBeUndefined();
    expect(validateExceptionName("")).toBe("Exception name is required.");
    expect(validateExceptionName("   ")).toBe("Exception name is required.");
    expect(validateExceptionName("Holiday_Override")).toContain("DNS-1123");
    expect(validateExceptionName("-bad-start")).toContain("DNS-1123");
    expect(validateExceptionName("bad space")).toContain("DNS-1123");
  });

  it("renders literal editable name with Generate button, plus Reason and Source/Reference inputs", () => {
    const createHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, {
        mode: "create",
        defaultPlanName: "staging-app",
        defaultNamespace: "staging",
      }),
    );
    expect(createHtml).toContain('data-exception-name="true"');
    expect(createHtml).toContain('placeholder="e.g., holiday-override"');
    expect(createHtml).toContain('data-generate-name="true"');
    expect(createHtml).toContain(">Generate</button>");
    expect(createHtml).not.toContain('data-generated-names-list="true"');
    expect(createHtml).toContain('data-exception-reason="true"');
    expect(createHtml).toContain('data-exception-reference="true"');
    expect(createHtml).toContain("Email subject or Slack thread link");
    expect(createHtml).toContain('data-plan-picker-search="true"');
    expect(createHtml).toContain('data-selected-plan-count="true"');

    const editableEx = makeException({ source: "hibernator", editable: true, reason: "UI" });
    editableEx.metadata.annotations = {
      [EXCEPTION_REASON_ANNOTATION]: "Ramadan support",
      [EXCEPTION_REFERENCE_ANNOTATION]: "https://slack.example/archives/C1/p999",
    };
    const editHtml = renderToStaticMarkup(
      React.createElement(ExceptionForm, { mode: "edit", initialException: editableEx }),
    );
    expect(editHtml).toContain('data-exception-reason="true"');
    expect(editHtml).toContain("Ramadan support");
    expect(editHtml).toContain('data-exception-reference="true"');
    expect(editHtml).toContain("https://slack.example/archives/C1/p999");
  });
});
