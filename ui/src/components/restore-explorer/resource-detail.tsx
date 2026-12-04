import type { ReactNode } from "react";
import type { RestoreResource, RestoreTarget } from "@/lib/api/types";
import { formatStateJson } from "@/lib/views/restore-data";
import { TimezoneTimestamp } from "../timezone-timestamp";
import { ExcludedBadge, MissedBadge, TargetStateBadge } from "./badges";
import { CopyJsonButton } from "./copy-json-button";

export interface ResourceDetailProps {
  target: RestoreTarget;
  resource: RestoreResource;
  planTimezone?: string;
  /** Buttons for changing this resource. Absent when the user can't change restore data. */
  actions?: ReactNode;
}

export function ResourceDetail({ target, resource, planTimezone = "UTC", actions }: ResourceDetailProps) {
  const json = formatStateJson(resource.state);
  return (
    <section className="restore-detail" aria-labelledby="restore-detail-heading">
      <h2 id="restore-detail-heading" className="section-title restore-detail__title">
        <span className="mono">{target.target}</span>
        <span aria-hidden="true"> › </span>
        <span className="mono">{resource.id}</span>
      </h2>

      <div className="row restore-detail__badges">
        <TargetStateBadge target={target} />
        {resource.excluded ? <ExcludedBadge /> : null}
        {resource.staleCount > 0 ? <MissedBadge count={resource.staleCount} /> : null}
      </div>

      <dl className="detail-list">
        <dt>Captured</dt>
        <dd>
          <TimezoneTimestamp iso={target.capturedAt} planTimezone={planTimezone} inline />
        </dd>
        <dt>Reported</dt>
        <dd>
          <TimezoneTimestamp iso={resource.lastReportedAt} planTimezone={planTimezone} inline />
        </dd>
        <dt>Cycle</dt>
        <dd>{target.cycleId ? <span className="mono">{target.cycleId}</span> : <span className="muted">None</span>}</dd>
      </dl>

      <div className="restore-detail__state">
        <div className="row restore-detail__state-header">
          <h3 className="restore-detail__subtitle">Saved state</h3>
          <CopyJsonButton text={json} />
        </div>
        <pre className="yaml-block">
          <code>{json}</code>
        </pre>
      </div>

      {actions ? <div className="actions restore-detail__actions">{actions}</div> : null}
    </section>
  );
}
