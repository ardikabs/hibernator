"use client";

import { AppLink } from "@/components/app-link";
import { TimezoneTimestamp, formatRelativeCountdown } from "@/components/timezone-timestamp";
import type { HibernatePlan, ScheduleEventOperation } from "@/lib/api/types";
import { planTimelineHref, planUpcomingHref } from "@/lib/views/plan-detail";

export interface PlanNextScheduleProps {
  plan: HibernatePlan;
}

function NextOperationBadge({ operation }: { operation: ScheduleEventOperation }) {
  const tone = operation === "WakeUp" ? "active" : "hibernated";
  const label = operation === "WakeUp" ? "Wake Up" : "Hibernate";

  return (
    <span className={`status-badge status-badge--${tone} status-badge--compact`} data-operation={operation}>
      <span className="status-badge__dot" aria-hidden="true" />
      <span>{label}</span>
    </span>
  );
}

/**
 * Compact inline summary of a HibernatePlan's next scheduled transition with
 * direct shortcuts to the pre-filtered Timeline and Upcoming Events views.
 */
export function PlanNextSchedule({ plan }: PlanNextScheduleProps) {
  const planRef = { namespace: plan.metadata.namespace, name: plan.metadata.name };
  const planTimezone = plan.spec.schedule.timezone;
  const timelineHref = planTimelineHref(planRef);
  const upcomingHref = planUpcomingHref(planRef);

  const suspended = plan.controls?.suspended ?? plan.spec.suspend ?? false;
  const suspendedInSpec = plan.controls?.suspendedInSpec ?? plan.spec.suspend ?? false;
  const suspendUntil = plan.controls?.suspendUntil;
  const override = plan.controls?.override;
  const hasOffHours = plan.spec.schedule.offHours.length > 0;
  const nextEvent = plan.nextEvent;

  return (
    <div className="next-schedule" aria-label="Upcoming schedule summary">
      <div className="next-schedule__body">
        <div className="next-schedule__label">Next scheduled transition</div>

        {suspended ? (
          <div className="next-schedule__details">
            <span className="tag tag--warn">Schedule suspended</span>
            <span className="muted">
              {suspendedInSpec ? (
                <>Paused via spec.suspend until resumed.</>
              ) : suspendUntil ? (
                <>
                  Resumes{" "}
                  <TimezoneTimestamp iso={suspendUntil} planTimezone={planTimezone} inline />.
                  Check Timeline or Upcoming to inspect transitions after resumption.
                </>
              ) : (
                <>Paused until resumed.</>
              )}
            </span>
          </div>
        ) : !hasOffHours ? (
          <div className="next-schedule__details">
            <span className="muted">
              No off-hours windows configured, so no transitions are scheduled.
            </span>
          </div>
        ) : nextEvent ? (
          <>
            <div className="next-schedule__details">
              <NextOperationBadge operation={nextEvent.operation} />
              <strong className="tabular-nums">{formatRelativeCountdown(nextEvent.inSeconds)}</strong>
              <TimezoneTimestamp iso={nextEvent.time} planTimezone={planTimezone} inline />
              {nextEvent.exceptionName ? (
                <span className="tag tag--warn">Exception: {nextEvent.exceptionName}</span>
              ) : nextEvent.cause ? (
                <span className="tag">{nextEvent.cause}</span>
              ) : null}
            </div>
            {override ? (
              <div className="next-schedule__note muted">
                Manual override ({override.target === "wakeup" ? "wake up" : "hibernate"}) is active;
                scheduled transitions are ignored until it ends.
              </div>
            ) : null}
          </>
        ) : (
          <div className="next-schedule__details">
            <span className="muted">
              No upcoming transition in the lookahead window. Inspect the timeline for active exception overlays.
            </span>
          </div>
        )}
      </div>

      <div className="actions">
        <AppLink href={timelineHref} className="btn btn--sm">
          View on Timeline
        </AppLink>
        <AppLink href={upcomingHref} className="btn btn--sm">
          Upcoming Events
        </AppLink>
      </div>
    </div>
  );
}
