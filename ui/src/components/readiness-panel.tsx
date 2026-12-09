"use client";

import type { PlanReadiness, ReadinessStatus } from "@/lib/api/types";
import { StatusBadge } from "./status-badge";
import { TimezoneTimestamp } from "./timezone-timestamp";

export function formatReadinessLabel(status: ReadinessStatus): string {
  if (status === "Ready") {
    return "Ready to wake";
  }
  return status;
}

export interface ReadinessPanelProps {
  readiness: PlanReadiness;
  planTimezone: string;
}

export function ReadinessPanel({ readiness, planTimezone }: ReadinessPanelProps) {
  const targets = readiness.targets ?? [];

  return (
    <section className="panel" aria-labelledby="wakeup-readiness-heading">
      <div className="panel__header">
        <div>
          <h2 id="wakeup-readiness-heading" className="section-title" style={{ marginBottom: "0.2rem" }}>
            Wakeup Readiness
          </h2>
          <p className="page-subtitle" style={{ marginTop: 0 }}>
            {readiness.summary}
          </p>
        </div>
        <StatusBadge status={readiness.status} label={formatReadinessLabel(readiness.status)} />
      </div>

      {readiness.status === "Degraded" ? (
        <div className="banner banner--warning" role="status" style={{ marginBottom: "0.85rem" }}>
          One or more targets have incomplete, excluded, or stale restore data. Review per-target details before the next wakeup.
        </div>
      ) : null}

      {targets.length === 0 ? (
        <div className="state-box">
          <h3 className="state-box__title">No target readiness data recorded</h3>
          <p className="state-box__message">
            Restore data is captured during shutdown and used to verify wakeup readiness per target.
          </p>
        </div>
      ) : (
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Target</th>
                <th>Executor</th>
                <th>Status</th>
                <th>Restore Data</th>
                <th>Capture Quality</th>
                <th>Resources</th>
                <th>Captured At</th>
                <th>Cycle</th>
                <th>Notes</th>
              </tr>
            </thead>
            <tbody>
              {targets.map((target) => {
                const excluded = target.excludedKeys ?? [];
                const stale = target.staleKeys ?? [];

                return (
                  <tr key={`${target.target}:${target.executor}`}>
                    <td>
                      <span className="mono">{target.target}</span>
                    </td>
                    <td>
                      <span className="tag">{target.executor}</span>
                    </td>
                    <td>
                      <StatusBadge
                        status={target.status}
                        label={formatReadinessLabel(target.status)}
                        compact
                      />
                    </td>
                    <td>{target.hasRestoreData ? "Yes" : "No"}</td>
                    <td>
                      {target.hasRestoreData ? (
                        target.isLive ? (
                          <span className="tag">Live capture</span>
                        ) : target.status === "Restored" ? (
                          <span className="tag">Consumed (restored)</span>
                        ) : (
                          <span className="tag tag--warn">Stale or static</span>
                        )
                      ) : (
                        <span className="muted">None</span>
                      )}
                    </td>
                    <td className="tabular-nums">{target.resourceCount}</td>
                    <td>
                      <TimezoneTimestamp iso={target.capturedAt} planTimezone={planTimezone} />
                    </td>
                    <td>
                      {target.cycleId ? (
                        <span className="mono">{target.cycleId}</span>
                      ) : (
                        <span className="muted">None</span>
                      )}
                    </td>
                    <td>
                      <div className="stack" style={{ gap: "0.35rem" }}>
                        {target.message ? <span>{target.message}</span> : null}
                        {excluded.length > 0 ? (
                          <div className="row" style={{ gap: "0.3rem" }}>
                            <span className="tag tag--warn">
                              Excluded keys ({excluded.length}): {excluded.join(", ")}
                            </span>
                          </div>
                        ) : null}
                        {stale.length > 0 ? (
                          <div className="row" style={{ gap: "0.3rem" }}>
                            <span className="tag tag--error">
                              Stale keys ({stale.length}): {stale.join(", ")}
                            </span>
                          </div>
                        ) : null}
                        {!target.message && excluded.length === 0 && stale.length === 0 ? (
                          <span className="muted">No issues reported</span>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
