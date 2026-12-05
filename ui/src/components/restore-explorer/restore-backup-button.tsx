"use client";

import { useState } from "react";
import type { ParsedApiError } from "@/lib/api/types";
import { describeRestoreChangeError } from "@/lib/views/restore-explorer";

/** One click inside a change dialog to download the target's entry before changing it. */
export function RestoreBackupButton({
  onBackup,
  disabled = false,
}: {
  onBackup: () => Promise<ParsedApiError | null>;
  disabled?: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<{ ok: boolean; text: string } | null>(null);

  async function backup() {
    setBusy(true);
    setMessage(null);
    const error = await onBackup();
    setBusy(false);
    setMessage(error ? { ok: false, text: describeRestoreChangeError(error) } : { ok: true, text: "Backup downloaded." });
  }

  return (
    <div className="row">
      <button type="button" className="btn btn--sm" disabled={busy || disabled} onClick={() => void backup()}>
        {busy ? "Exporting..." : "Export a backup first"}
      </button>
      <span className={message?.ok === false ? "field__hint restore-dialog__error" : "field__hint"} role="status">
        {message?.text ?? ""}
      </span>
    </div>
  );
}
