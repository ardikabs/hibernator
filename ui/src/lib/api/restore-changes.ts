// Calls behind the restore data explorer's change dialogs: one edit, and the backup download.
import { downloadJsonFile } from "@/lib/yaml/export";
import { createBrowserApiClient } from "./client";
import {
  parseApiError,
  type ParsedApiError,
  type PlanRestoreResponse,
  type RestoreChangeRequest,
} from "./types";

/** A change as the dialogs build it; the page adds the `resourceVersion` it last read. */
export type RestoreChangeBody = Omit<RestoreChangeRequest, "resourceVersion">;

const NETWORK_ERROR: ParsedApiError = {
  status: 0,
  code: "network_error",
  message: "Unable to reach the Hibernator API. Check your network connection and retry.",
};

export type RestoreChangeOutcome = { data: PlanRestoreResponse } | { error: ParsedApiError };

/** Applies one edit. On success `data` is the restore data as read after the write. */
export async function postRestoreChange(
  namespace: string,
  name: string,
  body: RestoreChangeRequest,
): Promise<RestoreChangeOutcome> {
  try {
    const { data, error, response } = await createBrowserApiClient().POST(
      "/api/v1/plans/{namespace}/{name}/restore/changes",
      { params: { path: { namespace, name } }, body },
    );
    if (error || !data) {
      return { error: parseApiError(error, response.status) };
    }
    return { data };
  } catch {
    return { error: NETWORK_ERROR };
  }
}

/** The file name an exported entry is saved under. */
export function restoreBackupFilename(plan: string, target: string): string {
  return `${plan}-${target}.json`;
}

/**
 * Downloads one target's entry exactly as the server sends it (what `restore export` writes), so it
 * can be imported again. Resolves to an error to show, or null once the download started.
 */
export async function downloadRestoreBackup(
  namespace: string,
  name: string,
  target: string,
): Promise<ParsedApiError | null> {
  try {
    const { data, error, response } = await createBrowserApiClient().GET(
      "/api/v1/plans/{namespace}/{name}/restore/export",
      { params: { path: { namespace, name }, query: { target } }, parseAs: "text" },
    );
    if (error || typeof data !== "string") {
      return parseApiError(error, response.status);
    }
    downloadJsonFile(restoreBackupFilename(name, target), data);
    return null;
  } catch {
    return NETWORK_ERROR;
  }
}
