import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

// Next.js uses automatic JSX runtime while Vitest's esbuild transform defaults to classic React.createElement.
(globalThis as unknown as { React: typeof React }).React = React;
import {
  PlanDagView,
  canLiveTailExecution,
  resolveExecutionLogId,
} from "@/components/plan-dag-view";
import type { ExecutionStatus, HibernatePlan, PlanPhase } from "@/lib/api/types";

function makeExecution(overrides: Partial<ExecutionStatus> = {}): ExecutionStatus {
  return {
    target: "db",
    state: "Running",
    ...overrides,
  };
}

describe("resolveExecutionLogId", () => {
  it("returns undefined when there is no execution", () => {
    expect(resolveExecutionLogId(undefined)).toBeUndefined();
  });

  it("prefers the API-normalized executionId over logsRef", () => {
    const exec = makeExecution({
      executionId: "nightly-db-1764496800",
      logsRef: "execution-id://something-else",
    });
    expect(resolveExecutionLogId(exec)).toBe("nightly-db-1764496800");
  });

  it("strips the execution-id:// scheme from logsRef when executionId is absent", () => {
    const exec = makeExecution({ logsRef: "execution-id://nightly-db-1764496800" });
    expect(resolveExecutionLogId(exec)).toBe("nightly-db-1764496800");
  });

  it("passes through a logsRef that carries no scheme", () => {
    const exec = makeExecution({ logsRef: " nightly-db-1764496800 " });
    expect(resolveExecutionLogId(exec)).toBe("nightly-db-1764496800");
  });

  it("returns undefined when logsRef holds only the scheme", () => {
    expect(resolveExecutionLogId(makeExecution({ logsRef: "execution-id://" }))).toBeUndefined();
  });

  it("does not fall back to jobRef, whose Job name never equals the execution ID", () => {
    const exec = makeExecution({ jobRef: "team-a/runner-nightly-db-x7k2q" });
    expect(resolveExecutionLogId(exec)).toBeUndefined();
  });
});

function makePlan(
  phase: PlanPhase,
  executions: ExecutionStatus[],
  historyExecutionId = "nightly-db-1764400000",
): HibernatePlan {
  return {
    metadata: { name: "nightly", namespace: "team-a" },
    spec: {
      schedule: {
        timezone: "UTC",
        offHours: [{ start: "20:00", end: "06:00", daysOfWeek: ["MON"] }],
      },
      execution: { strategy: { type: "Sequential" } },
      targets: [
        { name: "db", type: "rds", connectorRef: { kind: "CloudProvider", name: "aws" } },
      ],
    },
    status: {
      phase,
      currentCycleID: "cycle-2",
      executions,
      executionHistory: [
        {
          cycleId: "cycle-1",
          shutdownExecution: {
            operation: "shutdown",
            startTime: "2026-11-30T20:00:00Z",
            endTime: "2026-11-30T20:05:00Z",
            success: true,
            targetResults: [
              {
                target: "rds/db",
                state: "Completed",
                attempts: 1,
                executionId: historyExecutionId,
              },
            ],
          },
        },
      ],
    },
    ownership: { source: "hibernator", editable: true, reason: "" },
    readiness: { status: "Ready", summary: "" },
  } as HibernatePlan;
}

describe("canLiveTailExecution", () => {
  const running = makeExecution({ state: "Running", executionId: "nightly-db-1764496800" });

  it("allows tailing a running execution while the plan is mid-operation", () => {
    expect(canLiveTailExecution(makePlan("Hibernating", [running]), "nightly-db-1764496800")).toBe(
      true,
    );
    expect(
      canLiveTailExecution(
        makePlan("WakingUp", [makeExecution({ state: "Pending", executionId: "nightly-db-1" })]),
        "nightly-db-1",
      ),
    ).toBe(true);
  });

  it("resolves the execution through logsRef when executionId is absent", () => {
    const viaLogsRef = makeExecution({ state: "Running", logsRef: "execution-id://nightly-db-2" });
    expect(canLiveTailExecution(makePlan("Hibernating", [viaLogsRef]), "nightly-db-2")).toBe(true);
  });

  it("refuses finished executions in the current cycle", () => {
    for (const state of ["Completed", "Failed", "Aborted", "Skipped"] as const) {
      const exec = makeExecution({ state, executionId: "nightly-db-1764496800" });
      expect(canLiveTailExecution(makePlan("Hibernating", [exec]), "nightly-db-1764496800")).toBe(
        false,
      );
    }
  });

  it("refuses a Running state left behind once the plan settled", () => {
    for (const phase of ["Hibernated", "Active", "Suspended", "Pending"] as const) {
      expect(canLiveTailExecution(makePlan(phase, [running]), "nightly-db-1764496800")).toBe(false);
    }
  });

  it("allows tailing a sibling runner still in flight after a Strict failure moved the plan to Error", () => {
    expect(canLiveTailExecution(makePlan("Error", [running]), "nightly-db-1764496800")).toBe(true);
    const pending = makeExecution({ state: "Pending", executionId: "nightly-db-3" });
    expect(canLiveTailExecution(makePlan("Error", [pending]), "nightly-db-3")).toBe(true);
  });

  it("refuses finished executions while the plan is in Error", () => {
    for (const state of ["Completed", "Failed"] as const) {
      const exec = makeExecution({ state, executionId: "nightly-db-1764496800" });
      expect(canLiveTailExecution(makePlan("Error", [exec]), "nightly-db-1764496800")).toBe(false);
    }
  });

  it("refuses an entry that already has finishedAt even if its state still reads Running", () => {
    const finished = makeExecution({
      state: "Running",
      executionId: "nightly-db-1764496800",
      finishedAt: "2026-12-01T10:05:00Z",
    });
    expect(canLiveTailExecution(makePlan("Error", [finished]), "nightly-db-1764496800")).toBe(false);
    expect(
      canLiveTailExecution(makePlan("Hibernating", [finished]), "nightly-db-1764496800"),
    ).toBe(false);
  });

  it("refuses execution IDs that only appear in recorded history", () => {
    expect(canLiveTailExecution(makePlan("Hibernating", [running]), "nightly-db-1764400000")).toBe(
      false,
    );
  });

  it("refuses a missing execution ID", () => {
    expect(canLiveTailExecution(makePlan("Hibernating", [running]), undefined)).toBe(false);
  });
});

describe("PlanDagView log controls", () => {
  const onSelectExecution = () => undefined;

  it("offers live tailing for a running execution in the current cycle", () => {
    const plan = makePlan("Hibernating", [
      makeExecution({ state: "Running", executionId: "nightly-db-1764496800" }),
    ]);
    const html = renderToStaticMarkup(React.createElement(PlanDagView, { plan, onSelectExecution }));
    expect(html).toContain("Tail Runner Logs");
  });

  it("marks the button pressed while viewing, so clicking it again reads as stopping", () => {
    const plan = makePlan("Hibernating", [
      makeExecution({ state: "Running", executionId: "nightly-db-1764496800" }),
    ]);
    const html = renderToStaticMarkup(
      React.createElement(PlanDagView, {
        plan,
        onSelectExecution,
        onStopViewing: () => undefined,
        selectedExecutionId: "nightly-db-1764496800",
      }),
    );
    expect(html).toContain("Viewing Live Logs");
    expect(html).toContain('aria-pressed="true"');
    expect(html).toContain('title="Click to stop viewing these logs"');
  });

  it("shows the execution ID without a tail button once the execution finished", () => {
    const plan = makePlan("Hibernated", [
      makeExecution({ state: "Completed", executionId: "nightly-db-1764496800" }),
    ]);
    const html = renderToStaticMarkup(React.createElement(PlanDagView, { plan, onSelectExecution }));
    expect(html).not.toContain("Tail Runner Logs");
    expect(html).not.toContain("Tail Logs");
    expect(html).toContain("nightly-db-1764496800");
    expect(html).toContain("nightly-db-1764400000");
    expect(html).toContain('data-live-logs-unavailable="true"');
  });
});

describe("PlanDagView execution history", () => {
  const onSelectExecution = () => undefined;

  it("links the execution cell to its live logs instead of a separate button", () => {
    const plan = makePlan(
      "Hibernating",
      [makeExecution({ state: "Running", executionId: "nightly-db-1764496800" })],
      "nightly-db-1764496800",
    );
    const html = renderToStaticMarkup(React.createElement(PlanDagView, { plan, onSelectExecution }));
    expect(html).toContain('href="#live-logs"');
    expect(html).toContain('data-execution-link="nightly-db-1764496800"');
    expect(html).not.toContain("Tail Logs");
  });

  it("shows a finished execution's ID as text, not a link", () => {
    const plan = makePlan("Hibernated", []);
    const html = renderToStaticMarkup(React.createElement(PlanDagView, { plan, onSelectExecution }));
    expect(html).not.toContain('data-execution-link="nightly-db-1764400000"');
    expect(html).toContain("nightly-db-1764400000");
  });
});
