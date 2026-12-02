"use client";

import Link from "next/link";
import { useMemo, useState } from "react";
import type { TimelineLayer, TimelinePlanRow, TimelineSegment } from "@/lib/api/types";
import {
  TIMELINE_RANGE_LABELS,
  buildTimelineTicks,
  computeNowMarkerPercent,
  formatTimelineLayerLabel,
  projectTimelineSegments,
  type TimelineRangeKey,
} from "@/lib/views/timeline";
import { StatusBadge } from "./status-badge";
import { TimezoneTimestamp } from "./timezone-timestamp";

const LEGEND_LAYERS: readonly TimelineLayer[] = [
  "active",
  "base",
  "extend",
  "suspend",
  "replace",
];

const RANGE_OPTIONS: readonly TimelineRangeKey[] = ["today", "7d", "30d"];

interface SelectedSegmentDetail {
  planNamespace: string;
  planName: string;
  planTimezone: string;
  segment: TimelineSegment;
}

export interface GanttTimelineProps {
  from: string;
  to: string;
  plans: TimelinePlanRow[];
  range: TimelineRangeKey;
  onRangeChange?: (next: TimelineRangeKey) => void;
  now?: Date;
}

export function GanttTimeline({
  from,
  to,
  plans,
  range,
  onRangeChange,
  now,
}: GanttTimelineProps) {
  const [expandedPlans, setExpandedPlans] = useState<Record<string, boolean>>({});
  const [selected, setSelected] = useState<SelectedSegmentDetail | null>(null);

  const ticks = useMemo(() => buildTimelineTicks(from, to, range), [from, to, range]);
  const nowPercent = useMemo(() => computeNowMarkerPercent(from, to, now), [from, to, now]);

  function togglePlanTargets(planKey: string) {
    setExpandedPlans((prev) => ({
      ...prev,
      [planKey]: !prev[planKey],
    }));
  }

  return (
    <div className="stack">
      <div className="panel">
        <div className="panel__header" style={{ marginBottom: 0 }}>
          <div className="gantt__legend" aria-label="Schedule layer legend">
            {LEGEND_LAYERS.map((layer) => (
              <span key={layer} className="gantt__legend-item">
                <span
                  className={`gantt__swatch gantt__segment--${layer}`}
                  aria-hidden="true"
                />
                <span>{formatTimelineLayerLabel(layer)}</span>
              </span>
            ))}
            {nowPercent !== null ? (
              <span className="gantt__legend-item">
                <span
                  className="gantt__swatch"
                  style={{ width: "3px", background: "var(--status-error-dot)" }}
                  aria-hidden="true"
                />
                <span>Now</span>
              </span>
            ) : null}
          </div>

          {onRangeChange ? (
            <div className="actions" role="group" aria-label="Timeline range">
              {RANGE_OPTIONS.map((option) => (
                <button
                  key={option}
                  type="button"
                  className={`btn btn--sm${range === option ? " btn--active" : ""}`}
                  aria-pressed={range === option}
                  onClick={() => onRangeChange(option)}
                >
                  {TIMELINE_RANGE_LABELS[option]}
                </button>
              ))}
            </div>
          ) : null}
        </div>
      </div>

      {selected ? (
        <div className="banner banner--info" role="status" aria-live="polite">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <div className="row">
              <strong>
                {selected.planNamespace}/{selected.planName}
              </strong>
              <StatusBadge status={selected.segment.effectiveState} compact />
              <span className="tag">{formatTimelineLayerLabel(selected.segment.layer)}</span>
              {selected.segment.exceptionName ? (
                <span className="tag tag--warn">Exception: {selected.segment.exceptionName}</span>
              ) : null}
            </div>
            <button
              type="button"
              className="btn btn--sm"
              onClick={() => setSelected(null)}
            >
              Dismiss
            </button>
          </div>
          <div className="row" style={{ marginTop: "0.45rem", gap: "1rem", fontSize: "0.84rem" }}>
            <span>Cause: {selected.segment.cause}</span>
            <span>
              Start:{" "}
              <TimezoneTimestamp
                iso={selected.segment.start}
                planTimezone={selected.planTimezone}
                inline
              />
            </span>
            <span>
              End:{" "}
              <TimezoneTimestamp
                iso={selected.segment.end}
                planTimezone={selected.planTimezone}
                inline
              />
            </span>
          </div>
        </div>
      ) : null}

      <div className="gantt" role="region" aria-label="Fleet schedule timeline">
        <div className="gantt__header">
          <div className="gantt__label-cell">Plan</div>
          <div className="gantt__track-cell" style={{ minHeight: "34px" }}>
            <div style={{ position: "relative", height: "20px" }}>
              {ticks.map((tick) => (
                <span
                  key={tick.iso}
                  className="tabular-nums"
                  style={{
                    position: "absolute",
                    left: `${tick.percent}%`,
                    transform:
                      tick.percent > 85
                        ? "translateX(-100%)"
                        : tick.percent > 10
                          ? "translateX(-50%)"
                          : "none",
                    whiteSpace: "nowrap",
                    fontSize: "0.75rem",
                  }}
                >
                  {tick.label}
                </span>
              ))}
              {nowPercent !== null ? (
                <div
                  className="gantt__now-line"
                  style={{ left: `${nowPercent}%` }}
                  aria-hidden="true"
                />
              ) : null}
            </div>
          </div>
        </div>

        {plans.map((plan) => {
          const planKey = `${plan.namespace}/${plan.name}`;
          const projected = projectTimelineSegments(plan.segments, from, to);
          const targets = plan.targets ?? [];
          const isExpanded = Boolean(expandedPlans[planKey]);

          return (
            <div key={planKey} className="gantt__row">
              <div className="gantt__label-cell">
                <div className="row" style={{ justifyContent: "space-between", alignItems: "flex-start" }}>
                  <div>
                    <Link
                      href={`/plans/${encodeURIComponent(plan.namespace)}/${encodeURIComponent(plan.name)}`}
                      style={{ fontWeight: 600 }}
                    >
                      {plan.name}
                    </Link>
                    <div className="row" style={{ marginTop: "0.25rem", gap: "0.35rem" }}>
                      <span className="tag">{plan.namespace}</span>
                      <StatusBadge status={plan.phase} compact />
                    </div>
                  </div>
                </div>
                <div className="row" style={{ marginTop: "0.35rem", justifyContent: "space-between" }}>
                  <span className="muted mono" style={{ fontSize: "0.75rem" }}>
                    {plan.timezone}
                  </span>
                  {targets.length > 0 ? (
                    <button
                      type="button"
                      className="btn btn--sm"
                      aria-expanded={isExpanded}
                      onClick={() => togglePlanTargets(planKey)}
                    >
                      {isExpanded ? "Hide targets" : `${targets.length} target${targets.length === 1 ? "" : "s"}`}
                    </button>
                  ) : null}
                </div>
                {isExpanded && targets.length > 0 ? (
                  <ul
                    style={{
                      listStyle: "none",
                      margin: "0.5rem 0 0",
                      padding: "0.4rem 0 0",
                      borderTop: "1px solid var(--border-subtle)",
                      display: "flex",
                      flexDirection: "column",
                      gap: "0.3rem",
                    }}
                  >
                    {targets.map((target) => (
                      <li
                        key={target.name}
                        className="row"
                        style={{ justifyContent: "space-between", fontSize: "0.78rem" }}
                      >
                        <span className="mono">{target.name}</span>
                        <span className="tag">{target.executor}</span>
                      </li>
                    ))}
                  </ul>
                ) : null}
              </div>

              <div className="gantt__track-cell">
                <div className="gantt__track" aria-label={`Schedule track for ${planKey}`}>
                  {projected.map((item, idx) => {
                    const seg = item.segment;
                    const tooltip = [
                      `${planKey}: ${seg.effectiveState}`,
                      `Layer: ${formatTimelineLayerLabel(seg.layer)}`,
                      `Cause: ${seg.cause}`,
                      seg.exceptionName ? `Exception: ${seg.exceptionName}` : null,
                      `Window: ${seg.start} to ${seg.end}`,
                    ]
                      .filter(Boolean)
                      .join(" | ");

                    return (
                      <button
                        key={`${seg.start}-${seg.end}-${seg.layer}-${idx}`}
                        type="button"
                        className={`gantt__segment gantt__segment--${seg.layer}`}
                        style={{
                          left: `${item.leftPercent}%`,
                          width: `${item.widthPercent}%`,
                          border: "none",
                          padding: 0,
                          cursor: "pointer",
                        }}
                        title={tooltip}
                        aria-label={tooltip}
                        onMouseEnter={() =>
                          setSelected({
                            planNamespace: plan.namespace,
                            planName: plan.name,
                            planTimezone: plan.timezone,
                            segment: seg,
                          })
                        }
                        onFocus={() =>
                          setSelected({
                            planNamespace: plan.namespace,
                            planName: plan.name,
                            planTimezone: plan.timezone,
                            segment: seg,
                          })
                        }
                        onClick={() =>
                          setSelected({
                            planNamespace: plan.namespace,
                            planName: plan.name,
                            planTimezone: plan.timezone,
                            segment: seg,
                          })
                        }
                      />
                    );
                  })}

                  {nowPercent !== null ? (
                    <div
                      className="gantt__now-line"
                      style={{ left: `${nowPercent}%` }}
                      title="Current time"
                      data-now-percent={nowPercent}
                    />
                  ) : null}
                </div>
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}
