import type { ExceptionState, ExecutionState, PlanPhase, ReadinessStatus } from "@/lib/api/types";

export type BadgeStatus = PlanPhase | ExecutionState | ExceptionState | ReadinessStatus;

export type BadgeTone = "active" | "hibernated" | "transition" | "warning" | "error" | "neutral";

const TONE_MAP: Record<BadgeStatus, BadgeTone> = {
  Active: "active",
  Completed: "active",
  Ready: "active",
  Restored: "active",
  Hibernated: "hibernated",
  Hibernating: "transition",
  WakingUp: "transition",
  Running: "transition",
  Suspended: "warning",
  Degraded: "warning",
  Detached: "warning",
  Aborted: "warning",
  Error: "error",
  Failed: "error",
  Pending: "neutral",
  Skipped: "neutral",
  Expired: "neutral",
  Unknown: "neutral",
};

const LABEL_MAP: Partial<Record<BadgeStatus, string>> = {
  WakingUp: "Waking Up",
};

export function getStatusTone(status: BadgeStatus): BadgeTone {
  return TONE_MAP[status] ?? "neutral";
}

export interface StatusBadgeProps {
  status: BadgeStatus;
  label?: string;
  compact?: boolean;
}

export function StatusBadge({ status, label, compact = false }: StatusBadgeProps) {
  const tone = getStatusTone(status);
  const text = label ?? LABEL_MAP[status] ?? status;

  return (
    <span
      className={`status-badge status-badge--${tone}${compact ? " status-badge--compact" : ""}`}
      data-status={status}
    >
      <span className="status-badge__dot" aria-hidden="true" />
      <span>{text}</span>
    </span>
  );
}
