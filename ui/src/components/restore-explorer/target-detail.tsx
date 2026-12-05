import type { ReactNode } from "react";
import type { RestoreTarget } from "@/lib/api/types";
import { TimezoneTimestamp } from "../timezone-timestamp";
import { TargetStateBadge } from "./badges";

export interface TargetDetailProps {
  target: RestoreTarget;
  planTimezone?: string;
  /** Buttons for changing this target. Absent when the user can't change restore data. */
  actions?: ReactNode;
}

export function TargetDetail({ target, planTimezone = "UTC", actions }: TargetDetailProps) {
  const total = target.resources.length;
  const excluded = target.resources.filter((r) => r.excluded).length;
  const stale = target.resources.filter((r) => r.staleCount > 0).length;
  return (
    <section className="restore-detail" aria-labelledby="restore-detail-heading">
      <h2 id="restore-detail-heading" className="section-title restore-detail__title">
        <span className="mono">{target.target}</span>
      </h2>

      <div className="row restore-detail__badges">
        <TargetStateBadge target={target} />
        {!target.inPlan ? <span className="tag tag--warn">Not in the plan</span> : null}
      </div>

      {!target.inPlan ? (
        <p className="field__hint">The plan no longer has this target. Its saved data is never used by a wakeup.</p>
      ) : null}

      {target.error ? (
        <div className="banner banner--error" role="alert">
          This entry couldn&apos;t be read: {target.error}
        </div>
      ) : (
        <dl className="detail-list">
          <dt>Executor</dt>
          <dd>{target.executor ? <span className="tag">{target.executor}</span> : <span className="muted">Unknown</span>}</dd>
          <dt>Entry version</dt>
          <dd className="tabular-nums">{target.version}</dd>
          <dt>Cycle</dt>
          <dd>{target.cycleId ? <span className="mono">{target.cycleId}</span> : <span className="muted">None</span>}</dd>
          <dt>Captured</dt>
          <dd>
            <TimezoneTimestamp iso={target.capturedAt} planTimezone={planTimezone} inline />
          </dd>
          <dt>Live</dt>
          <dd>{target.isLive ? "Yes" : "No"}</dd>
          <dt>Restored</dt>
          <dd>{target.restored ? "Yes" : "No"}</dd>
          <dt>Resources</dt>
          <dd className="tabular-nums">
            {total} total, {excluded} excluded, {stale} stale
          </dd>
        </dl>
      )}

      {actions ? <div className="actions restore-detail__actions">{actions}</div> : null}
    </section>
  );
}
