"use client";

import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import type { ParsedApiError } from "@/lib/api/types";
import { describeRestoreChangeError, type RestoreChangeAvailability } from "@/lib/views/restore-explorer";
import { RestoreBackupButton } from "./restore-backup-button";

/** What every change dialog needs from the page. */
export interface RestoreDialogBaseProps {
  availability: RestoreChangeAvailability;
  /** Downloads the target's entry. Resolves to an error to show, or null when it worked. */
  onBackup: () => Promise<ParsedApiError | null>;
  onClose: () => void;
  /** Closes the dialog and reopens it on freshly loaded data. Offered after a `restore_changed` refusal. */
  onReload?: () => void;
}

/** "Reload and start over" for a change refused because the restore data moved on. */
export function ReloadAction({ error, onReload, disabled = false }: { error: ParsedApiError; onReload?: () => void; disabled?: boolean }) {
  if (error.code !== "restore_changed" || !onReload) {
    return null;
  }
  return (
    <div className="actions" style={{ marginTop: "0.5rem" }}>
      <button type="button" className="btn btn--sm" disabled={disabled} onClick={onReload}>
        Reload and start over
      </button>
    </div>
  );
}

export interface RestoreChangeDialogProps extends RestoreDialogBaseProps {
  title: ReactNode;
  /** The one line of the page warning that applies to this change. */
  warning: string;
  confirmLabel: string;
  busyLabel: string;
  /** Holds the confirm button back until the body is complete. */
  confirmDisabled?: boolean;
  confirmTitle?: string;
  /** Applies the change. Resolves to an error to show in the dialog, or null when it worked. */
  onSubmit: () => Promise<ParsedApiError | null>;
  children?: ReactNode;
}

/**
 * The shell shared by the restore change dialogs: title, the warning for this change, a one-click
 * backup, the body, any error, and Cancel / confirm. Mount it to open it; the page unmounts it
 * after a successful change.
 */
export function RestoreChangeDialog({
  title,
  warning,
  availability,
  confirmLabel,
  busyLabel,
  confirmDisabled = false,
  confirmTitle,
  onBackup,
  onSubmit,
  onClose,
  onReload,
  children,
}: RestoreChangeDialogProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ParsedApiError | null>(null);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (dialog && !dialog.open) {
      dialog.showModal();
    }
  }, []);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || confirmDisabled || !availability.allowed) {
      return;
    }
    setBusy(true);
    setError(null);
    const result = await onSubmit();
    setBusy(false);
    if (result) {
      setError(result);
    }
  }

  const blocked = !availability.allowed;
  return (
    <dialog
      ref={dialogRef}
      className="action-dialog restore-dialog"
      aria-labelledby={titleId}
      onCancel={(event) => {
        event.preventDefault();
        if (!busy) {
          onClose();
        }
      }}
    >
      <form className="stack" style={{ gap: "0.9rem" }} onSubmit={(event) => void submit(event)}>
        <h2 id={titleId} className="section-title" style={{ margin: 0 }}>
          {title}
        </h2>
        <div className="banner banner--warning">{warning}</div>
        {availability.note ? <p className="field__hint">{availability.note}</p> : null}
        <RestoreBackupButton onBackup={onBackup} disabled={busy} />
        {children}
        {error ? (
          <div className="banner banner--error" role="alert">
            {describeRestoreChangeError(error)}
            <ReloadAction error={error} onReload={onReload} disabled={busy} />
          </div>
        ) : null}
        <div className="actions" style={{ justifyContent: "flex-end" }}>
          <button type="button" className="btn btn--sm" disabled={busy} onClick={onClose}>
            Cancel
          </button>
          <button
            type="submit"
            className="btn btn--primary btn--sm"
            disabled={busy || confirmDisabled || blocked}
            title={blocked ? availability.reason : confirmTitle}
          >
            {busy ? busyLabel : confirmLabel}
          </button>
        </div>
      </form>
    </dialog>
  );
}
