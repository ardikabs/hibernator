"use client";

import { useId, useState } from "react";
import type { RestoreChangeBody } from "@/lib/api/restore-changes";
import type { ParsedApiError, RestoreTarget } from "@/lib/api/types";
import { deleteConfirmationMatches } from "@/lib/views/delete-confirmation";
import { diffEntryResources, parseImportFile, type EntryDiff } from "@/lib/views/restore-explorer";
import { RestoreChangeDialog, type RestoreDialogBaseProps } from "./restore-change-dialog";

export interface ImportDialogProps extends RestoreDialogBaseProps {
  target: RestoreTarget;
  onApply: (change: RestoreChangeBody) => Promise<ParsedApiError | null>;
}

/** What an import would add, drop or rewrite, as a count line and the ids behind each count. */
export function ImportSummary({ diff }: { diff: EntryDiff }) {
  const groups: { label: string; ids: string[] }[] = [
    { label: "Added", ids: diff.added },
    { label: "Removed", ids: diff.removed },
    { label: "Changed", ids: diff.changed },
  ];
  return (
    <div className="stack" style={{ gap: "0.4rem" }}>
      <p className="field__label" style={{ margin: 0 }} role="status">
        {diff.added.length} added, {diff.removed.length} removed, {diff.changed.length} changed
      </p>
      {groups
        .filter((g) => g.ids.length > 0)
        .map((g) => (
          <details key={g.label}>
            <summary>
              {g.label} ({g.ids.length})
            </summary>
            <ul className="restore-dialog__ids mono">
              {g.ids.map((id) => (
                <li key={id}>{id}</li>
              ))}
            </ul>
          </details>
        ))}
    </div>
  );
}

type Loaded = { fileName: string; entry: Record<string, unknown> };

/** Replaces a target's entry from an exported file, after showing what changes and asking for its name. */
export function ImportDialog({ target, onApply, ...base }: ImportDialogProps) {
  const fileId = useId();
  const nameId = useId();
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const [fileError, setFileError] = useState("");
  const [typed, setTyped] = useState("");

  async function onFile(file: File | undefined) {
    setLoaded(null);
    setFileError("");
    setTyped("");
    if (!file) {
      return;
    }
    const result = parseImportFile(await file.text(), target.target);
    if (result.ok) {
      setLoaded({ fileName: file.name, entry: result.entry });
    } else {
      setFileError(result.error);
    }
  }

  const confirmed = deleteConfirmationMatches(typed, target.target);
  return (
    <RestoreChangeDialog
      {...base}
      title={
        <>
          Import restore data: <span className="mono">{target.target}</span>
        </>
      }
      warning={`This replaces everything saved for ${target.target}.`}
      confirmLabel="Import"
      busyLabel="Importing..."
      confirmDisabled={!loaded || !confirmed}
      confirmTitle={!loaded ? "Choose a file first." : !confirmed ? "Type the target name to confirm." : undefined}
      onSubmit={() =>
        loaded ? onApply({ op: "import", target: target.target, entry: loaded.entry }) : Promise.resolve(null)
      }
    >
      <div className="field">
        <label htmlFor={fileId} className="field__label">
          Exported file (.json)
        </label>
        <input id={fileId} type="file" accept="application/json,.json" onChange={(e) => void onFile(e.target.files?.[0])} />
        {fileError ? (
          <span className="field__hint restore-dialog__error" role="alert">
            {fileError}
          </span>
        ) : null}
      </div>
      {loaded ? (
        <>
          <ImportSummary diff={diffEntryResources(target, loaded.entry)} />
          <div className="field">
            <label htmlFor={nameId} className="field__label">
              Type <span className="mono">{target.target}</span> to confirm
            </label>
            <input
              id={nameId}
              className="input mono"
              value={typed}
              onChange={(event) => setTyped(event.target.value)}
              autoComplete="off"
              autoCapitalize="off"
              spellCheck={false}
            />
          </div>
        </>
      ) : null}
    </RestoreChangeDialog>
  );
}
