"use client";

import type { RestoreChangeBody } from "@/lib/api/restore-changes";
import type { ParsedApiError } from "@/lib/api/types";
import { ConfirmDeleteDialog } from "../confirm-delete-dialog";
import { RestoreBackupButton } from "./restore-backup-button";
import { ReloadAction, type RestoreDialogBaseProps } from "./restore-change-dialog";

export interface RemoveResourceDialogProps extends RestoreDialogBaseProps {
  namespace: string;
  target: string;
  resourceId: string;
  onApply: (change: RestoreChangeBody) => Promise<ParsedApiError | null>;
}

/** Removes one resource's saved state and status, after the person types its id. */
export function RemoveResourceDialog({
  namespace,
  target,
  resourceId,
  availability,
  onBackup,
  onClose,
  onReload,
  onApply,
}: RemoveResourceDialogProps) {
  return (
    <ConfirmDeleteDialog
      noun="resource"
      namespace={namespace}
      name={resourceId}
      title={
        <>
          Remove <span className="mono">{resourceId}</span> from restore data?
        </>
      }
      confirmLabel="Remove from restore data"
      busyLabel="Removing..."
      hideNamespace
      consequences={["The next wakeup won't restore it, and it's captured again at the next hibernation."]}
      extra={
        <>
          {availability.note ? <p className="field__hint">{availability.note}</p> : null}
          <RestoreBackupButton onBackup={onBackup} />
        </>
      }
      errorExtra={(error) => <ReloadAction error={error} onReload={onReload} />}
      onConfirm={() => onApply({ op: "remove", target, resourceIds: [resourceId] })}
      onCancel={onClose}
      onDeleted={() => {}}
    />
  );
}
