import type { PlanPhase } from "@/lib/api/types";
import { TimezoneTimestamp } from "../timezone-timestamp";

export interface RestoreSubtitleProps {
  /** Absent while the controller hasn't set one; the page doesn't invent a phase. */
  phase?: PlanPhase;
  nextWakeUp?: string;
  planTimezone: string;
}

export function RestoreSubtitle({ phase, nextWakeUp, planTimezone }: RestoreSubtitleProps) {
  return (
    <>
      Saved at hibernation, read at wakeup.
      {phase ? ` Plan is ${phase}` : null}
      {nextWakeUp ? (
        <>
          {phase ? "; next wakeup " : " Next wakeup "}
          <TimezoneTimestamp iso={nextWakeUp} planTimezone={planTimezone} inline />
        </>
      ) : null}
      {phase || nextWakeUp ? "." : null}
    </>
  );
}
