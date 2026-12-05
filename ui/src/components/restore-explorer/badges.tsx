import type { RestoreTarget } from "@/lib/api/types";
import { describeRestoreTargetState } from "@/lib/views/restore-data";
import { StatusBadge } from "../status-badge";

/** The runner stops restoring a resource at the first missed capture and removes it at this many (cmd/runner/state/accumulator.go maxStaleCount). */
export const MAX_MISSED_CAPTURES = 3;

/** Help for the missed-captures badge. Pass the count for a badge, or "N" for the legend. */
export function missedHelp(count: number | "N"): string {
  const span = count === 1 ? "the last hibernation" : `the last ${count} hibernations`;
  return `The executor didn't report this resource in ${span}, so the next wakeup doesn't restore it. It's removed after ${MAX_MISSED_CAPTURES} missed captures.`;
}

/** Hover text and legend entries both read from here, so the two can't drift apart. */
export const BADGE_HELP = {
  live: "The state was captured while the resource was running.",
  notLive:
    "The state was captured after the resource was already down, so it may not describe how it ran.",
  excluded: "The next wakeup skips this resource. The marker clears by itself at the next full hibernation.",
  restored:
    "The wakeup already used this target's entry; changes now only matter if the plan hibernates and wakes from this same data again.",
} as const;

export function missedCapturesLabel(count: number): string {
  return `Missed ${count} ${count === 1 ? "capture" : "captures"}`;
}

/**
 * Live, Not live, Restored or Unreadable: what the target's saved data is good for. A restored
 * target shows no Live / Not live badge: the controller clears isLive in the same patch that marks
 * a target restored (internal/restore/manager.go), so it would nearly always say "Not live" and
 * suggest the data is unreliable when it was simply used.
 */
export function TargetStateBadge({ target }: { target: RestoreTarget }) {
  const state = describeRestoreTargetState(target);
  const title =
    state.key === "live"
      ? BADGE_HELP.live
      : state.key === "notLive"
        ? BADGE_HELP.notLive
        : state.key === "restored"
          ? BADGE_HELP.restored
          : state.hint;
  return (
    <span title={title}>
      <StatusBadge status={state.badge} label={state.label} compact />
    </span>
  );
}

export function ExcludedBadge() {
  return (
    <span className="tag tag--warn" title={BADGE_HELP.excluded}>
      <span aria-hidden="true">⊘</span>Excluded
    </span>
  );
}

export function MissedBadge({ count }: { count: number }) {
  return (
    <span className="tag tag--error" title={missedHelp(count)}>
      {missedCapturesLabel(count)}
    </span>
  );
}

const LEGEND: { term: string; text: string }[] = [
  { term: "Live", text: BADGE_HELP.live },
  { term: "Not live", text: BADGE_HELP.notLive },
  { term: "Excluded", text: BADGE_HELP.excluded },
  { term: "Missed N captures", text: missedHelp("N") },
  { term: "Restored", text: BADGE_HELP.restored },
];

export function RestoreLegend() {
  return (
    <section className="restore-explorer__legend" aria-labelledby="restore-legend-heading">
      <h3 id="restore-legend-heading" className="restore-explorer__legend-title">
        What the badges mean
      </h3>
      <dl className="restore-explorer__legend-list">
        {LEGEND.map((item) => (
          <div key={item.term}>
            <dt>{item.term}</dt>
            <dd>{item.text}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}
