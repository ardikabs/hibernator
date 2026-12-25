"use client";

import { useEffect, useId, useRef, type FormEvent, type ReactNode } from "react";
import type { ParsedApiError } from "@/lib/api/types";

/**
 * Non-retriable write failures (400 Bad Request, 403 Forbidden, 409 Conflict,
 * 422 Unprocessable Entity) should close the confirmation dialog and surface on
 * the page-level error banner so the user can read them while editing the form.
 * Transient errors (5xx, 429, network failures) stay inside the dialog for retry.
 */
export function shouldSurfaceWriteErrorOnPage(error: Pick<ParsedApiError, "status">): boolean {
  return (
    error.status === 400 ||
    error.status === 403 ||
    error.status === 409 ||
    error.status === 422
  );
}

export interface ConfirmWriteItem {
  label: string;
  value: ReactNode;
}

export interface ConfirmWriteListItem {
  primary: string;
  secondary?: string;
}

export interface ConfirmWriteListSection {
  heading: string;
  items: ConfirmWriteListItem[];
}

export interface ConfirmWriteDialogProps {
  title: string;
  description?: string;
  items: ConfirmWriteItem[];
  listSection?: ConfirmWriteListSection;
  warnings?: string[];
  confirmLabel: string;
  busyLabel?: string;
  submitting: boolean;
  error?: string;
  onConfirm: () => void;
  onCancel: () => void;
}

/**
 * Accessible modal confirmation dialog showing a short structured review before
 * mutating cluster resources. Mount it to open it.
 */
export function ConfirmWriteDialog({
  title,
  description,
  items,
  listSection,
  warnings,
  confirmLabel,
  busyLabel,
  submitting,
  error,
  onConfirm,
  onCancel,
}: ConfirmWriteDialogProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const descId = useId();

  useEffect(() => {
    const dialog = dialogRef.current;
    if (dialog && !dialog.open && typeof dialog.showModal === "function") {
      dialog.showModal();
    }
  }, []);

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    event.stopPropagation();
    if (submitting) {
      return;
    }
    onConfirm();
  }

  return (
    <dialog
      ref={dialogRef}
      className="action-dialog confirm-write-dialog"
      aria-labelledby={titleId}
      aria-describedby={description ? descId : undefined}
      onCancel={(event) => {
        event.preventDefault();
        if (!submitting) {
          onCancel();
        }
      }}
    >
      <form className="stack" style={{ gap: "0.9rem" }} onSubmit={handleSubmit}>
        <div>
          <h2 id={titleId} className="section-title" style={{ margin: 0 }}>
            {title}
          </h2>
          {description ? (
            <p id={descId} className="confirm-write-dialog__desc">
              {description}
            </p>
          ) : null}
        </div>

        {items.length > 0 ? (
          <dl className="detail-list confirm-write-dialog__review">
            {items.map((item) => (
              <div key={item.label} className="confirm-write-dialog__row">
                <dt>{item.label}</dt>
                <dd>{item.value}</dd>
              </div>
            ))}
          </dl>
        ) : null}

        {listSection && listSection.items.length > 0 ? (
          <div className="confirm-write-dialog__list-section">
            <div className="confirm-write-dialog__list-heading">{listSection.heading}</div>
            <ul className="confirm-write-dialog__list">
              {listSection.items.map((entry, idx) => (
                <li key={`${entry.primary}-${entry.secondary ?? ""}-${idx}`}>
                  <span className="mono">{entry.primary}</span>
                  {entry.secondary ? (
                    <span className="muted confirm-write-dialog__list-secondary">{entry.secondary}</span>
                  ) : null}
                </li>
              ))}
            </ul>
          </div>
        ) : null}

        {warnings && warnings.length > 0 ? (
          <div className="banner banner--warning" role="status">
            <ul className="delete-dialog__consequences">
              {warnings.map((warning) => (
                <li key={warning}>{warning}</li>
              ))}
            </ul>
          </div>
        ) : null}

        {error ? (
          <div className="banner banner--error" role="alert">
            {error}
          </div>
        ) : null}

        <div className="actions" style={{ justifyContent: "flex-end" }}>
          <button type="button" className="btn btn--sm" disabled={submitting} onClick={onCancel}>
            Cancel
          </button>
          <button type="submit" className="btn btn--primary btn--sm" disabled={submitting} autoFocus>
            {submitting ? (busyLabel ?? "Saving...") : confirmLabel}
          </button>
        </div>
      </form>
    </dialog>
  );
}
