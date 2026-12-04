"use client";

import type { RestoreChangeBody } from "@/lib/api/restore-changes";
import type { ParsedApiError } from "@/lib/api/types";
import { RestoreChangeDialog, type RestoreDialogBaseProps } from "./restore-change-dialog";

export interface ExclusionDialogProps extends RestoreDialogBaseProps {
  mode: "exclude" | "include";
  target: string;
  resourceId: string;
  onApply: (change: RestoreChangeBody) => Promise<ParsedApiError | null>;
}

const COPY = {
  exclude: {
    title: "Exclude from next wakeup",
    warning: "The next wakeup leaves this resource down until someone brings it back.",
    confirm: "Exclude",
    busy: "Excluding...",
  },
  include: {
    title: "Include in next wakeup",
    warning: "The next wakeup brings this resource back using the state saved here.",
    confirm: "Include",
    busy: "Including...",
  },
} as const;

/** Toggles one resource's excluded marker. Reversible, so it needs no typing. */
export function ExclusionDialog({ mode, target, resourceId, onApply, ...base }: ExclusionDialogProps) {
  const copy = COPY[mode];
  return (
    <RestoreChangeDialog
      {...base}
      title={
        <>
          {copy.title}: <span className="mono">{resourceId}</span>
        </>
      }
      warning={copy.warning}
      confirmLabel={copy.confirm}
      busyLabel={copy.busy}
      onSubmit={() => onApply({ op: mode, target, resourceIds: [resourceId] })}
    />
  );
}
