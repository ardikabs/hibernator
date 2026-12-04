"use client";

import { useId, useMemo, useState } from "react";
import type { RestoreChangeBody } from "@/lib/api/restore-changes";
import type { ParsedApiError, RestoreResource } from "@/lib/api/types";
import { diffJsonLines } from "@/lib/views/json-diff";
import { formatStateJson } from "@/lib/views/restore-data";
import { parseStateDraft } from "@/lib/views/restore-explorer";
import { RestoreChangeDialog, type RestoreDialogBaseProps } from "./restore-change-dialog";

export interface EditStateDialogProps extends RestoreDialogBaseProps {
  target: string;
  resource: RestoreResource;
  onApply: (change: RestoreChangeBody) => Promise<ParsedApiError | null>;
  /** Starting text of the editor. Defaults to the saved state. */
  initialDraft?: string;
}

const DIFF_MARK = { same: " ", added: "+", removed: "-" } as const;

/** Edits one resource's saved state; Save needs valid JSON that differs from what is saved. */
export function EditStateDialog({ target, resource, onApply, initialDraft, ...base }: EditStateDialogProps) {
  const editorId = useId();
  const [draft, setDraft] = useState(() => initialDraft ?? formatStateJson(resource.state));
  const parsed = useMemo(() => parseStateDraft(draft), [draft]);
  const diff = useMemo(() => (parsed.ok ? diffJsonLines(resource.state, parsed.state) : []), [parsed, resource.state]);
  const changed = diff.some((line) => line.kind !== "same");

  return (
    <RestoreChangeDialog
      {...base}
      title={
        <>
          Edit state: <span className="mono">{resource.id}</span>
        </>
      }
      warning="The next wakeup restores this resource with exactly this state."
      confirmLabel="Save state"
      busyLabel="Saving..."
      confirmDisabled={!parsed.ok || !changed}
      confirmTitle={!parsed.ok ? "Fix the JSON first." : !changed ? "Change the state to save it." : undefined}
      onSubmit={() =>
        parsed.ok
          ? onApply({ op: "editState", target, resourceIds: [resource.id], state: parsed.state })
          : Promise.resolve(null)
      }
    >
      <div className="field">
        <label htmlFor={editorId} className="field__label">
          Saved state (JSON object)
        </label>
        <textarea
          id={editorId}
          className="textarea mono restore-dialog__editor"
          value={draft}
          onChange={(event) => setDraft(event.target.value)}
          spellCheck={false}
          autoCapitalize="off"
          autoComplete="off"
          rows={10}
        />
        {parsed.ok ? null : (
          <span className="field__hint restore-dialog__error" role="alert">
            {parsed.error}
          </span>
        )}
      </div>
      {parsed.ok ? (
        <div className="field">
          <span className="field__label">Changes</span>
          {changed ? (
            <pre className="yaml-block restore-diff" aria-label="Before and after">
              <code>
                {diff.map((line, i) => (
                  <span key={i} className={`restore-diff__line restore-diff__line--${line.kind}`}>
                    {DIFF_MARK[line.kind]} {line.text}
                  </span>
                ))}
              </code>
            </pre>
          ) : (
            <span className="field__hint">No changes yet.</span>
          )}
        </div>
      ) : null}
    </RestoreChangeDialog>
  );
}
