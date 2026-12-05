"use client";

import { useState } from "react";
import type { RestoreChangeBody } from "@/lib/api/restore-changes";
import type { ParsedApiError, RestoreTarget } from "@/lib/api/types";
import { RestoreChangeDialog, type RestoreDialogBaseProps } from "./restore-change-dialog";

export interface ChooseResourcesDialogProps extends RestoreDialogBaseProps {
  target: RestoreTarget;
  onApply: (change: RestoreChangeBody) => Promise<ParsedApiError | null>;
}

/** Checked resources are restored at the next wakeup; the rest are excluded (the CLI's `prune`). */
export function ChooseResourcesDialog({ target, onApply, ...base }: ChooseResourcesDialogProps) {
  const [kept, setKept] = useState<Set<string>>(() => new Set(target.resources.filter((r) => !r.excluded).map((r) => r.id)));

  const newlyExcluded = target.resources.filter((r) => !r.excluded && !kept.has(r.id)).length;
  const newlyIncluded = target.resources.filter((r) => r.excluded && kept.has(r.id)).length;
  const nothingToSave = newlyExcluded === 0 && newlyIncluded === 0;

  function toggle(id: string) {
    setKept((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  }

  return (
    <RestoreChangeDialog
      {...base}
      title={
        <>
          Choose resources for next wakeup: <span className="mono">{target.target}</span>
        </>
      }
      warning="The next wakeup brings back only the checked resources and leaves the others down until someone brings them back."
      confirmLabel="Save choice"
      busyLabel="Saving..."
      confirmDisabled={nothingToSave || kept.size === 0}
      confirmTitle={kept.size === 0 ? "Check at least one resource." : undefined}
      onSubmit={() =>
        onApply({
          op: "keepOnly",
          target: target.target,
          resourceIds: target.resources.filter((r) => kept.has(r.id)).map((r) => r.id),
        })
      }
    >
      <fieldset className="restore-checklist">
        <legend className="field__label">Bring back at the next wakeup</legend>
        {target.resources.map((r) => (
          <label key={r.id} className="restore-checklist__item">
            <input type="checkbox" checked={kept.has(r.id)} onChange={() => toggle(r.id)} />
            <span className="mono">{r.id}</span>
          </label>
        ))}
      </fieldset>
      <p className="field__hint" role="status">
        {newlyExcluded} excluded, {newlyIncluded} included
      </p>
    </RestoreChangeDialog>
  );
}
