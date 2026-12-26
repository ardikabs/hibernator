// Which manual plan actions apply to a plan right now, and the request each one sends.
// Mirrors the preconditions of POST /api/v1/plans/{namespace}/{name}/actions/{action}
// (internal/api/server/plan_actions.go), which mirror kubectl-hibernator. The server stays the
// authority: this only keeps the menu from offering what it would refuse.
import type {
  CurrentUserResponse,
  HibernatePlan,
  OverridePhaseTarget,
  PlanAction,
  PlanActionRequest,
  PlanActionResponse,
  PlanControls,
  PlanOperation,
  PlanPhase,
  StatusBoardItem,
} from "@/lib/api/types";
import { zonedWallToInstant } from "@/lib/forms/zoned-time";

export const MAX_SUSPEND_REASON = 256;

export interface PlanActionContext {
  phase: PlanPhase;
  controls: PlanControls;
  currentOperation?: PlanOperation;
  /** ISO time of the next scheduled wakeup, when the schedule has one ahead. */
  nextWakeUp?: string;
  deleting?: boolean;
}

export interface PlanActionOption {
  action: PlanAction;
  label: string;
  /** One line on what happens, shown in the menu and the confirm dialog. */
  description: string;
}

/** The Casbin action that authorizes a plan action. Ending an override is part of override. */
export function casbinActionFor(action: PlanAction): string {
  return action === "cancel-override" ? "override" : action;
}

/**
 * The plan actions the signed-in user may run in at least one namespace, from /me. The server
 * still checks the namespace; until the user is known, nothing is offered.
 */
export function planActionPermissions(me: CurrentUserResponse | null): (casbinAction: string) => boolean {
  const rule = me?.permissions.rules.find((r) => r.resource === "plans");
  const allowed = new Set(rule?.actions ?? []);
  return (casbinAction) => allowed.has(casbinAction);
}

const IDLE: readonly PlanPhase[] = ["Active", "Hibernated"];

/** The actions valid for the plan's state that the user may run, in menu order. */
export function availablePlanActions(
  ctx: PlanActionContext,
  can: (casbinAction: string) => boolean,
): PlanActionOption[] {
  if (ctx.deleting) {
    return [];
  }
  const { controls, phase } = ctx;
  const idle = IDLE.includes(phase);
  const pending = Boolean(controls.pendingAction);
  const options: PlanActionOption[] = [];

  // A plan suspended in its spec is held by Git or the plan form; nothing here changes that.
  if (controls.suspendedInSpec) {
    return [];
  }

  if (controls.suspended && controls.suspendUntil) {
    options.push({
      action: "resume",
      label: "Resume now",
      description: "End the suspension now; the schedule takes over again.",
    });
  }

  options.push(
    controls.suspended
      ? {
          action: "suspend",
          label: "Adjust suspension",
          description: "Move the end of the suspension earlier or later.",
        }
      : {
          action: "suspend",
          label: "Suspend",
          description: "Hold the schedule until a deadline; the plan resumes on its own then.",
        },
  );

  if (!controls.suspended && idle) {
    if (controls.override) {
      options.push({
        action: "cancel-override",
        label: "End override",
        description: "Hand control back to the schedule.",
      });
    } else {
      options.push({
        action: "override",
        label: "Override schedule",
        description: "Force the plan to hibernate or wake up, ignoring the schedule.",
      });
      if (ctx.currentOperation && !pending) {
        options.push({
          action: "restart",
          label: "Restart last operation",
          description: `Re-run the last ${ctx.currentOperation === "shutdown" ? "hibernation" : "wakeup"} on every target.`,
        });
      }
    }
  }

  if (phase === "Error" && !pending) {
    options.push(
      {
        action: "retry",
        label: "Retry",
        description: "Retry the failed operation now.",
      },
      {
        action: "revert",
        label: "Revert",
        description: "Wake the targets that did hibernate and skip the ones that failed.",
      },
    );
  }

  if (phase === "Hibernating" && !pending) {
    options.push({
      action: "revert",
      label: "Revert",
      description:
        "Stop remaining hibernation stages, let running targets finish draining, and wake up targets that already hibernated.",
    });
  }

  if (phase === "Suspended" && controls.suspendedAtPhase === "Hibernating" && !pending) {
    options.push({
      action: "revert",
      label: "Revert",
      description: "Clear this suspension and wake up targets that hibernated before the plan was suspended.",
    });
  }

  return options.filter((o) => can(casbinActionFor(o.action)));
}

export function planActionContextFromBoardItem(item: StatusBoardItem): PlanActionContext {
  return {
    phase: item.phase,
    controls: item.controls ?? { suspended: item.suspend, suspendedInSpec: item.suspend },
    currentOperation: item.currentOperation,
    nextWakeUp: item.controls?.nextWakeUp ?? (item.nextEvent?.operation === "WakeUp" ? item.nextEvent.time : undefined),
    deleting: false,
  };
}

export function planActionContextFromPlan(plan: HibernatePlan): PlanActionContext {
  const specSuspend = Boolean(plan.spec.suspend);
  return {
    phase: plan.status.phase ?? "Pending",
    controls: plan.controls ?? { suspended: specSuspend, suspendedInSpec: specSuspend },
    currentOperation: plan.status.currentOperation,
    nextWakeUp: plan.controls?.nextWakeUp,
    deleting: false,
  };
}

export interface DeadlinePreset {
  label: string;
  seconds?: number;
  until?: string;
}

/**
 * Quick suspension lengths. "Until next wakeup" only when the schedule has one ahead, and,
 * when extending, only when it is later than the current deadline.
 */
export function suspendPresets(nextWakeUp: string | undefined, nowMs: number, suspendUntil?: string): DeadlinePreset[] {
  const presets: DeadlinePreset[] = [
    { label: "1 hour", seconds: 3600 },
    { label: "4 hours", seconds: 4 * 3600 },
    { label: "8 hours", seconds: 8 * 3600 },
  ];
  const wakeMs = nextWakeUp ? Date.parse(nextWakeUp) : NaN;
  const floorMs = Math.max(nowMs, suspendUntil ? Date.parse(suspendUntil) || 0 : 0);
  if (nextWakeUp && wakeMs > floorMs) {
    presets.push({ label: "Until next wakeup", until: nextWakeUp });
  }
  return presets;
}

export type DeadlineDraft =
  | { kind: "none" }
  | { kind: "duration"; seconds: number }
  /** An exact instant, as from a preset. */
  | { kind: "instant"; iso: string }
  /** A wall time typed into a datetime-local input, read in zone. */
  | { kind: "until"; wall: string; zone: string };

export interface PlanActionDraft {
  deadline?: DeadlineDraft;
  reason?: string;
  target?: OverridePhaseTarget;
  fresh?: boolean;
}

export type PlanActionRequestResult = { ok: true; body: PlanActionRequest } | { ok: false; error: string };

function resolveDeadline(
  d: DeadlineDraft | undefined,
  nowMs: number,
): { ok: true; fields: Pick<PlanActionRequest, "until" | "durationSeconds"> } | { ok: false; error: string } {
  if (!d || d.kind === "none") {
    return { ok: true, fields: {} };
  }
  if (d.kind === "duration") {
    if (!Number.isInteger(d.seconds) || d.seconds <= 0) {
      return { ok: false, error: "Pick a duration." };
    }
    return { ok: true, fields: { durationSeconds: d.seconds } };
  }
  let iso: string;
  if (d.kind === "instant") {
    iso = d.iso;
  } else {
    if (!d.wall.trim()) {
      return { ok: false, error: "Enter a date and time." };
    }
    const instant = zonedWallToInstant(d.wall, d.zone);
    if (!instant.ok) {
      return {
        ok: false,
        error:
          instant.reason === "nonexistent"
            ? `That time does not exist in ${d.zone} (clocks skip it).`
            : "Enter a valid date and time.",
      };
    }
    iso = instant.iso;
  }
  if (!(Date.parse(iso) > nowMs)) {
    return { ok: false, error: "Pick a time in the future." };
  }
  return { ok: true, fields: { until: iso } };
}

/** The request body for an action, or the reason the draft cannot be sent yet. */
export function buildPlanActionRequest(
  action: PlanAction,
  draft: PlanActionDraft,
  nowMs: number,
): PlanActionRequestResult {
  switch (action) {
    case "suspend": {
      if (!draft.deadline || draft.deadline.kind === "none") {
        return { ok: false, error: "Choose how long to suspend." };
      }
      const deadline = resolveDeadline(draft.deadline, nowMs);
      if (!deadline.ok) {
        return deadline;
      }
      const reason = (draft.reason ?? "").trim();
      if (reason.length > MAX_SUSPEND_REASON) {
        return { ok: false, error: `Keep the reason under ${MAX_SUSPEND_REASON} characters.` };
      }
      return { ok: true, body: { ...deadline.fields, ...(reason ? { reason } : {}) } };
    }
    case "override": {
      if (draft.target !== "hibernate" && draft.target !== "wakeup") {
        return { ok: false, error: "Choose hibernate or wake up." };
      }
      const deadline = resolveDeadline(draft.deadline, nowMs);
      if (!deadline.ok) {
        return deadline;
      }
      return {
        ok: true,
        body: { target: draft.target, ...deadline.fields, ...(draft.fresh ? { fresh: true } : {}) },
      };
    }
    case "restart":
      return { ok: true, body: draft.fresh ? { fresh: true } : {} };
    default:
      return { ok: true, body: {} };
  }
}

export interface RevertPostOutcome {
  willSuspend: boolean;
  summary: string;
  options: string[];
}

/**
 * Explains what phase the plan will settle into after revert completes, plus the
 * two ways to keep the plan active for specific hours when reverting inside a
 * hibernation window.
 */
export function describeRevertPostOutcome(
  controls: PlanControls | undefined,
  formatTime: (iso: string) => string,
): RevertPostOutcome | null {
  if (controls?.inHibernationWindow === true) {
    const until = controls.nextWakeUp ? ` until ${formatTime(controls.nextWakeUp)}` : "";
    return {
      willSuspend: true,
      summary: `After revert completes, this plan will enter Suspended${until} (annotation-only; spec.suspend stays unchanged).`,
      options: [
        "Adjust suspend-until (via Adjust suspension) to the time hibernation should resume.",
        "Apply a ScheduleException (type awake) for those hours, then release the Suspended status with Resume now.",
      ],
    };
  }
  if (controls?.inHibernationWindow === false) {
    return {
      willSuspend: false,
      summary: "After revert completes, this plan will return to Active and resume its normal schedule.",
      options: [],
    };
  }
  return null;
}

/**
 * The success line after an action, in plain words. Deadlines go through formatTime so they
 * show in the console's chosen timezone rather than as the server's UTC timestamps.
 */
export function describePlanActionResult(result: PlanActionResponse, formatTime: (iso: string) => string): string {
  const name = result.plan.metadata.name;
  const controls = result.plan.controls;
  switch (result.action) {
    case "suspend":
      return controls?.suspendUntil
        ? `${name} is suspended until ${formatTime(controls.suspendUntil)}.`
        : `${name} is suspended.`;
    case "resume":
      return `${name} resumed its schedule.`;
    case "override": {
      const held = controls?.override?.target === "hibernate" ? "hibernated" : "awake";
      const until = controls?.override?.until;
      return until ? `${name} is held ${held} until ${formatTime(until)}.` : `${name} is held ${held} until the override ends.`;
    }
    case "cancel-override":
      return `${name} is back on its schedule.`;
    case "restart":
      return `${name} will run its last operation again.`;
    case "retry":
      return `${name} will retry now.`;
    case "revert": {
      const base =
        result.plan.status?.phase === "Hibernating"
          ? `${name} will drain running targets and wake up the targets it hibernated.`
          : `${name} will wake the targets it hibernated.`;
      if (controls?.inHibernationWindow === true) {
        const until = controls.nextWakeUp ? ` until ${formatTime(controls.nextWakeUp)}` : "";
        return (
          `${base} It will settle in Suspended${until} (annotation-only). ` +
          `To keep it active for particular hours instead, either adjust suspend-until (Adjust suspension) ` +
          `or apply an awake ScheduleException and release Suspended (Resume now).`
        );
      }
      if (controls?.inHibernationWindow === false) {
        return `${base} Once complete, it will return to Active.`;
      }
      return base;
    }
    default:
      return result.message;
  }
}
