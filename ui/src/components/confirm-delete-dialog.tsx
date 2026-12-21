"use client";

import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import type { ParsedApiError } from "@/lib/api/types";
import { deleteConfirmationMatches } from "@/lib/views/delete-confirmation";

export interface ConfirmDeleteDialogProps {
  /** What is being deleted, in words: "plan", "exception". */
  noun: string;
  namespace: string;
  name: string;
  /** What deleting does, one sentence per line. */
  consequences: string[];
  /** Replaces the heading ("Delete <noun> <name>?"). */
  title?: ReactNode;
  /** Replaces the confirm button text ("Delete <noun>"). */
  confirmLabel?: string;
  /** Replaces the button text while working ("Deleting..."). */
  busyLabel?: string;
  /** Leaves out the "In namespace ..." hint, for things that aren't namespaced objects. */
  hideNamespace?: boolean;
  /** Extra content between the consequences and the name field, such as a backup button. */
  extra?: ReactNode;
  /** Extra content under the error message, such as a way to recover. */
  errorExtra?: (error: ParsedApiError) => ReactNode;
  /** Deletes the resource. Resolves to an error to show in the dialog, or null when it worked. */
  onConfirm: () => Promise<ParsedApiError | null>;
  /**
   * Optional handler invoked when onConfirm returns an error. Returning true signals that the
   * caller has surfaced the error (for example via a page banner) and closes the dialog instead
   * of keeping it open.
   */
  onError?: (error: ParsedApiError) => boolean | void;
  /** The dialog was dismissed without deleting. */
  onCancel: () => void;
  /** The resource was deleted; the caller navigates or refreshes. */
  onDeleted: () => void;
}

/**
 * A modal that says what deleting will do and asks for the resource's name before the
 * Delete button works, so a stray click can't delete anything. Mount it to open it.
 */
export function ConfirmDeleteDialog({
  noun,
  namespace,
  name,
  consequences,
  title,
  confirmLabel,
  busyLabel,
  hideNamespace = false,
  extra,
  errorExtra,
  onConfirm,
  onError,
  onCancel,
  onDeleted,
}: ConfirmDeleteDialogProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const inputId = useId();
  const [typed, setTyped] = useState("");
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const matches = deleteConfirmationMatches(typed, name);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (dialog && !dialog.open) {
      dialog.showModal();
    }
  }, []);

  async function onSubmit(event: React.FormEvent) {
    event.preventDefault();
    event.stopPropagation();
    if (!matches || deleting) {
      return;
    }
    setDeleting(true);
    setError(null);
    const result = await onConfirm();
    setDeleting(false);
    if (result) {
      if (onError?.(result) === true) {
        dialogRef.current?.close();
        return;
      }
      setError(result);
      return;
    }
    dialogRef.current?.close();
    onDeleted();
  }

  return (
    <dialog
      ref={dialogRef}
      className="action-dialog delete-dialog"
      aria-labelledby={titleId}
      onCancel={(event) => {
        event.preventDefault();
        if (!deleting) {
          onCancel();
        }
      }}
    >
      <form className="stack" style={{ gap: "0.9rem" }} onSubmit={(event) => void onSubmit(event)}>
        <h2 id={titleId} className="section-title" style={{ margin: 0 }}>
          {title ?? (
            <>
              Delete {noun} <span className="mono">{name}</span>?
            </>
          )}
        </h2>
        <div className="banner banner--warning">
          <ul className="delete-dialog__consequences">
            {consequences.map((line) => (
              <li key={line}>{line}</li>
            ))}
            <li>
              <strong>This can&apos;t be undone.</strong>
            </li>
          </ul>
        </div>
        {extra}
        <div className="field">
          <label htmlFor={inputId} className="field__label">
            Type <span className="mono">{name}</span> to confirm
          </label>
          <input
            id={inputId}
            className="input mono"
            value={typed}
            onChange={(event) => setTyped(event.target.value)}
            autoComplete="off"
            autoCapitalize="off"
            spellCheck={false}
            disabled={deleting}
            autoFocus
          />
          {hideNamespace ? null : (
            <span className="field__hint">
              In namespace <span className="mono">{namespace}</span>.
            </span>
          )}
        </div>
        {error ? (
          <div className="banner banner--error" role="alert">
            <strong>{error.status === 403 ? "Not allowed" : error.status === 409 ? "Can't delete" : "Failed"}: </strong>
            {error.message}
            {errorExtra?.(error)}
          </div>
        ) : null}
        <div className="actions" style={{ justifyContent: "flex-end" }}>
          <button type="button" className="btn btn--sm" disabled={deleting} onClick={onCancel}>
            Cancel
          </button>
          <button type="submit" className="btn btn--danger btn--sm" disabled={!matches || deleting}>
            {deleting ? (busyLabel ?? "Deleting...") : (confirmLabel ?? `Delete ${noun}`)}
          </button>
        </div>
      </form>
    </dialog>
  );
}
