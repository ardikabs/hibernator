import { describe, expect, it } from "vitest";
import type { CurrentUserResponse, HibernatePlan, StatusBoardItem } from "@/lib/api/types";
import {
  availablePlanActions,
  buildPlanActionRequest,
  casbinActionFor,
  describePlanActionResult,
  describeRevertPostOutcome,
  planActionContextFromBoardItem,
  planActionContextFromPlan,
  planActionPermissions,
  suspendPresets,
  type PlanActionContext,
} from "@/lib/views/plan-actions";

const NOW = Date.parse("2026-12-04T10:00:00Z");

function ctx(overrides: Partial<PlanActionContext> = {}): PlanActionContext {
  return {
    phase: "Active",
    controls: { suspended: false, suspendedInSpec: false },
    currentOperation: "wakeup",
    ...overrides,
  };
}

const all = () => true;

function actions(c: PlanActionContext, can: (a: string) => boolean = all) {
  return availablePlanActions(c, can).map((o) => o.action);
}

describe("availablePlanActions", () => {
  it("offers suspend, override and restart for an idle plan", () => {
    expect(actions(ctx())).toEqual(["suspend", "override", "restart"]);
    expect(actions(ctx({ phase: "Hibernated" }))).toEqual(["suspend", "override", "restart"]);
  });

  it("offers retry and revert only in Error", () => {
    expect(actions(ctx({ phase: "Error" }))).toEqual(["suspend", "retry", "revert"]);
  });

  it("offers resume for an annotation suspension and adjusts instead of suspending", () => {
    const c = ctx({
      phase: "Suspended",
      controls: { suspended: true, suspendedInSpec: false, suspendUntil: "2026-12-04T12:00:00Z" },
    });
    const opts = availablePlanActions(c, all);
    expect(opts.map((o) => o.action)).toEqual(["resume", "suspend"]);
    expect(opts.find((o) => o.action === "suspend")?.label).toBe("Adjust suspension");
  });

  it("offers nothing that would change spec for a plan suspended in its spec", () => {
    const c = ctx({ phase: "Suspended", controls: { suspended: true, suspendedInSpec: true } });
    expect(actions(c)).toEqual([]);
  });

  it("offers cancel instead of override and no restart while an override is active", () => {
    const c = ctx({
      phase: "Hibernated",
      controls: { suspended: false, suspendedInSpec: false, override: { target: "hibernate" } },
    });
    expect(actions(c)).toEqual(["suspend", "cancel-override"]);
  });

  it("hides restart without a recorded operation and while a one-shot action is pending", () => {
    expect(actions(ctx({ currentOperation: undefined }))).toEqual(["suspend", "override"]);
    expect(
      actions(ctx({ controls: { suspended: false, suspendedInSpec: false, pendingAction: "restart" } })),
    ).toEqual(["suspend", "override"]);
    expect(
      actions(
        ctx({ phase: "Error", controls: { suspended: false, suspendedInSpec: false, pendingAction: "retry" } }),
      ),
    ).toEqual(["suspend"]);
  });

  it("offers suspend and revert during Hibernating, and only suspend during WakingUp", () => {
    expect(actions(ctx({ phase: "Hibernating" }))).toEqual(["suspend", "revert"]);
    expect(
      actions(ctx({ phase: "Hibernating", controls: { suspended: false, suspendedInSpec: false, pendingAction: "revert" } })),
    ).toEqual(["suspend"]);
    expect(actions(ctx({ phase: "WakingUp" }))).toEqual(["suspend"]);
  });

  it("offers revert for an annotation suspension halted mid-hibernation, but not other suspended phases", () => {
    const haltedHibernating = ctx({
      phase: "Suspended",
      controls: {
        suspended: true,
        suspendedInSpec: false,
        suspendUntil: "2026-12-04T12:00:00Z",
        suspendedAtPhase: "Hibernating",
      },
    });
    expect(actions(haltedHibernating)).toEqual(["resume", "suspend", "revert"]);

    const haltedWakingUp = ctx({
      phase: "Suspended",
      controls: {
        suspended: true,
        suspendedInSpec: false,
        suspendUntil: "2026-12-04T12:00:00Z",
        suspendedAtPhase: "WakingUp",
      },
    });
    expect(actions(haltedWakingUp)).toEqual(["resume", "suspend"]);

    const specSuspended = ctx({
      phase: "Suspended",
      controls: {
        suspended: true,
        suspendedInSpec: true,
        suspendedAtPhase: "Hibernating",
      },
    });
    expect(actions(specSuspended)).toEqual([]);
  });

  it("drops actions the user may not run", () => {
    expect(actions(ctx(), (a) => a === "override")).toEqual(["override"]);
    const overridden = ctx({
      controls: { suspended: false, suspendedInSpec: false, override: { target: "wakeup" } },
    });
    // Ending an override is part of the override permission.
    expect(actions(overridden, (a) => a === "override")).toEqual(["cancel-override"]);
  });

  it("treats a plan being deleted as having no actions", () => {
    expect(actions(ctx({ deleting: true }))).toEqual([]);
  });
});

describe("planActionPermissions", () => {
  function me(rules: CurrentUserResponse["permissions"]["rules"]): CurrentUserResponse {
    return { subject: "github:bob", groups: [], permissions: { rules } };
  }

  it("reads plan actions from the plans rule", () => {
    const can = planActionPermissions(
      me([
        { resource: "exceptions", actions: ["get", "suspend"] },
        { resource: "plans", actions: ["get", "suspend", "resume"] },
      ]),
    );
    expect(can("suspend")).toBe(true);
    expect(can("resume")).toBe(true);
    expect(can("override")).toBe(false);
  });

  it("allows nothing until the user is known", () => {
    expect(planActionPermissions(null)("suspend")).toBe(false);
  });

  it("maps cancel-override to the override permission", () => {
    expect(casbinActionFor("cancel-override")).toBe("override");
    expect(casbinActionFor("retry")).toBe("retry");
  });
});

describe("context builders", () => {
  it("reads a status board item", () => {
    const item = {
      phase: "Hibernated",
      currentOperation: "shutdown",
      controls: { suspended: false, suspendedInSpec: false },
      nextEvent: { operation: "WakeUp", time: "2026-12-05T06:00:00Z", inSeconds: 1 },
    } as StatusBoardItem;
    expect(planActionContextFromBoardItem(item)).toEqual({
      phase: "Hibernated",
      currentOperation: "shutdown",
      controls: { suspended: false, suspendedInSpec: false },
      nextWakeUp: "2026-12-05T06:00:00Z",
      deleting: false,
    });
  });

  it("falls back to spec.suspend when the server sent no controls", () => {
    const plan = {
      metadata: { name: "p", namespace: "n" },
      spec: { suspend: true },
      status: { phase: "Suspended" },
    } as unknown as HibernatePlan;
    expect(planActionContextFromPlan(plan).controls).toEqual({ suspended: true, suspendedInSpec: true });
  });

  it("takes the next wakeup from the plan's controls", () => {
    const plan = {
      metadata: { name: "p", namespace: "n" },
      spec: {},
      status: { phase: "Active" },
      controls: { suspended: false, suspendedInSpec: false, nextWakeUp: "2026-12-05T06:00:00Z" },
    } as unknown as HibernatePlan;
    expect(planActionContextFromPlan(plan).nextWakeUp).toBe("2026-12-05T06:00:00Z");
  });

  it("prefers the board item's controls over its next event", () => {
    const item = {
      phase: "Active",
      controls: { suspended: false, suspendedInSpec: false, nextWakeUp: "2026-12-05T06:00:00Z" },
      nextEvent: { operation: "Hibernate", time: "2026-12-04T20:00:00Z", inSeconds: 1 },
    } as StatusBoardItem;
    expect(planActionContextFromBoardItem(item).nextWakeUp).toBe("2026-12-05T06:00:00Z");
  });
});

describe("suspendPresets", () => {
  it("offers fixed durations and the next wakeup when one is ahead", () => {
    const presets = suspendPresets("2026-12-05T06:00:00Z", NOW);
    expect(presets.map((p) => p.label)).toEqual(["1 hour", "4 hours", "8 hours", "Until next wakeup"]);
    expect(presets[3].until).toBe("2026-12-05T06:00:00Z");
  });

  it("skips the next wakeup when it is missing or past", () => {
    expect(suspendPresets(undefined, NOW)).toHaveLength(3);
    expect(suspendPresets("2026-12-04T09:00:00Z", NOW)).toHaveLength(3);
  });

  it("skips the next wakeup when it would shorten the current suspension", () => {
    expect(suspendPresets("2026-12-04T12:00:00Z", NOW, "2026-12-04T14:00:00Z")).toHaveLength(3);
    expect(suspendPresets("2026-12-05T06:00:00Z", NOW, "2026-12-04T14:00:00Z")).toHaveLength(4);
  });
});

describe("buildPlanActionRequest", () => {
  it("builds a suspend from a preset duration with a trimmed reason", () => {
    const res = buildPlanActionRequest(
      "suspend",
      { deadline: { kind: "duration", seconds: 3600 }, reason: "  deploy  " },
      NOW,
    );
    expect(res).toEqual({ ok: true, body: { durationSeconds: 3600, reason: "deploy" } });
  });

  it("converts a typed wall time in the entry zone to an instant", () => {
    const res = buildPlanActionRequest(
      "suspend",
      { deadline: { kind: "until", wall: "2026-12-04T19:30", zone: "Asia/Jakarta" }, reason: "" },
      NOW,
    );
    expect(res).toEqual({ ok: true, body: { until: "2026-12-04T12:30:00.000Z" } });
  });

  it("requires a future deadline for suspend", () => {
    expect(buildPlanActionRequest("suspend", { deadline: { kind: "none" } }, NOW)).toMatchObject({ ok: false });
    expect(
      buildPlanActionRequest(
        "suspend",
        { deadline: { kind: "until", wall: "2026-12-04T09:00", zone: "UTC" } },
        NOW,
      ),
    ).toEqual({ ok: false, error: "Pick a time in the future." });
    expect(
      buildPlanActionRequest("suspend", { deadline: { kind: "until", wall: "", zone: "UTC" } }, NOW),
    ).toEqual({ ok: false, error: "Enter a date and time." });
  });

  it("rejects an overlong reason", () => {
    const res = buildPlanActionRequest(
      "suspend",
      { deadline: { kind: "duration", seconds: 60 }, reason: "x".repeat(257) },
      NOW,
    );
    expect(res).toMatchObject({ ok: false });
  });

  it("builds an override with optional deadline and fresh", () => {
    expect(buildPlanActionRequest("override", { target: "wakeup", deadline: { kind: "none" } }, NOW)).toEqual({
      ok: true,
      body: { target: "wakeup" },
    });
    expect(
      buildPlanActionRequest(
        "override",
        { target: "hibernate", deadline: { kind: "duration", seconds: 7200 }, fresh: true },
        NOW,
      ),
    ).toEqual({ ok: true, body: { target: "hibernate", durationSeconds: 7200, fresh: true } });
    expect(buildPlanActionRequest("override", { deadline: { kind: "none" } }, NOW)).toEqual({
      ok: false,
      error: "Choose hibernate or wake up.",
    });
  });

  it("builds restart with fresh only when asked, and bodiless actions", () => {
    expect(buildPlanActionRequest("restart", { fresh: false }, NOW)).toEqual({ ok: true, body: {} });
    expect(buildPlanActionRequest("restart", { fresh: true }, NOW)).toEqual({ ok: true, body: { fresh: true } });
    for (const a of ["resume", "cancel-override", "retry", "revert"] as const) {
      expect(buildPlanActionRequest(a, {}, NOW)).toEqual({ ok: true, body: {} });
    }
  });
});

describe("describePlanActionResult", () => {
  const fmt = (iso: string) => `<${iso}>`;
  const result = (action: string, controls: Record<string, unknown>) =>
    ({ action, message: "server text", plan: { metadata: { name: "payments-sandbox" }, controls } }) as never;

  it("names the plan and formats deadlines with the given formatter, without kind jargon", () => {
    const text = describePlanActionResult(
      result("suspend", { suspended: true, suspendedInSpec: false, suspendUntil: "2026-12-04T11:00:00Z" }),
      fmt,
    );
    expect(text).toBe("payments-sandbox is suspended until <2026-12-04T11:00:00Z>.");
    expect(text).not.toMatch(/HibernatePlan|T\d\d:\d\d:\d\dZ$/);
  });

  it("describes each action in plain words", () => {
    const base = { suspended: false, suspendedInSpec: false };
    expect(describePlanActionResult(result("resume", base), fmt)).toBe("payments-sandbox resumed its schedule.");
    expect(describePlanActionResult(result("override", { ...base, override: { target: "wakeup" } }), fmt)).toBe(
      "payments-sandbox is held awake until the override ends.",
    );
    expect(
      describePlanActionResult(result("override", { ...base, override: { target: "hibernate", until: "2026-12-04T12:00:00Z" } }), fmt),
    ).toBe("payments-sandbox is held hibernated until <2026-12-04T12:00:00Z>.");
    expect(describePlanActionResult(result("cancel-override", base), fmt)).toBe("payments-sandbox is back on its schedule.");
    expect(describePlanActionResult(result("restart", base), fmt)).toBe("payments-sandbox will run its last operation again.");
    expect(describePlanActionResult(result("retry", base), fmt)).toBe("payments-sandbox will retry now.");
    expect(describePlanActionResult(result("revert", base), fmt)).toBe("payments-sandbox will wake the targets it hibernated.");
  });

  it("includes post-revert Suspended deadline and keep-active options when inside a hibernation window", () => {
    const res = {
      action: "revert",
      message: "server text",
      plan: {
        metadata: { name: "payments-sandbox" },
        status: { phase: "Hibernating" },
        controls: {
          suspended: false,
          suspendedInSpec: false,
          inHibernationWindow: true,
          nextWakeUp: "2026-12-05T07:00:00Z",
        },
      },
    } as never;
    const text = describePlanActionResult(res, fmt);
    expect(text).toContain("will drain running targets and wake up the targets it hibernated.");
    expect(text).toContain("Suspended until <2026-12-05T07:00:00Z>");
    expect(text).toContain("adjust suspend-until");
    expect(text).toContain("awake ScheduleException");
    expect(text).toContain("Resume now");
  });

  it("explains post-revert Active return when outside a hibernation window", () => {
    const text = describePlanActionResult(
      result("revert", { suspended: false, suspendedInSpec: false, inHibernationWindow: false }),
      fmt,
    );
    expect(text).toContain("Once complete, it will return to Active.");
    expect(text).not.toContain("Suspended");
  });
});

describe("describeRevertPostOutcome", () => {
  const fmt = (iso: string) => `<${iso}>`;

  it("warns about Suspended until nextWakeUp and lists both keep-active options during off-hours", () => {
    const out = describeRevertPostOutcome(
      {
        suspended: false,
        suspendedInSpec: false,
        inHibernationWindow: true,
        nextWakeUp: "2026-12-05T07:00:00Z",
      },
      fmt,
    );
    expect(out).not.toBeNull();
    expect(out?.willSuspend).toBe(true);
    expect(out?.summary).toContain("Suspended until <2026-12-05T07:00:00Z>");
    expect(out?.options).toHaveLength(2);
    expect(out?.options[0]).toContain("Adjust suspend-until");
    expect(out?.options[1]).toContain("ScheduleException (type awake)");
  });

  it("reports Active return during on-hours and null when unknown", () => {
    expect(describeRevertPostOutcome({ suspended: false, suspendedInSpec: false, inHibernationWindow: false }, fmt)).toEqual({
      willSuspend: false,
      summary: "After revert completes, this plan will return to Active and resume its normal schedule.",
      options: [],
    });
    expect(describeRevertPostOutcome({ suspended: false, suspendedInSpec: false }, fmt)).toBeNull();
  });
});
