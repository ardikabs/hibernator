"use client";

import { Fragment, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AppLink } from "@/components/app-link";
import { useParams, usePathname, useSearchParams } from "next/navigation";
import { useBasePath } from "@/components/base-path-context";
import { stripBasePath } from "@/lib/base-path";
import { useAppRouter } from "@/components/use-app-router";
import { createBrowserApiClient } from "@/lib/api/client";
import { downloadRestoreBackup, postRestoreChange, type RestoreChangeBody } from "@/lib/api/restore-changes";
import {
  parseApiError,
  type HibernatePlan,
  type ParsedApiError,
  type PlanRestoreResponse,
} from "@/lib/api/types";
import { useLatestRequest } from "@/lib/hooks/latest-request";
import { describeRestoreLoadError } from "@/lib/views/restore-data";
import {
  canUpdateRestore,
  describeRestoreChangeResult,
  explorerSelectionHref,
  openRestoreDialog,
  readExplorerSelection,
  restoreChangeRequest,
  type OpenedDialog,
  restoreChangeAvailability,
  type ExplorerSelection,
  type ResourceFilter,
} from "@/lib/views/restore-explorer";
import { RestoreLegend } from "@/components/restore-explorer/badges";
import { ChooseResourcesDialog } from "@/components/restore-explorer/choose-resources-dialog";
import { EditStateDialog } from "@/components/restore-explorer/edit-state-dialog";
import { ExclusionDialog } from "@/components/restore-explorer/exclusion-dialog";
import { ImportDialog } from "@/components/restore-explorer/import-dialog";
import { useCurrentUser } from "@/components/plan-actions-menu";
import { ResourceActions, TargetActions } from "@/components/restore-explorer/restore-actions";
import { RemoveResourceDialog } from "@/components/restore-explorer/remove-resource-dialog";
import { RestoreChangeBanner } from "@/components/restore-explorer/restore-change-banner";
import { ResourceDetail } from "@/components/restore-explorer/resource-detail";
import { NO_ENTRY_MESSAGE, RestoreTree, RestoreTreeControls } from "@/components/restore-explorer/restore-tree";
import { RestoreSubtitle } from "@/components/restore-explorer/restore-subtitle";
import { TargetDetail } from "@/components/restore-explorer/target-detail";
import { TimezoneTimestamp } from "@/components/timezone-timestamp";

/** The change dialog that is open, by target and resource id so it always reads the latest data. */
type ChangeDialog =
  | { kind: "exclusion"; mode: "exclude" | "include"; target: string; resource: string }
  | { kind: "edit"; target: string; resource: string }
  | { kind: "remove"; target: string; resource: string }
  | { kind: "choose"; target: string }
  | { kind: "import"; target: string };

interface Notice {
  kind: "success" | "error";
  text: string;
}

function decodeParam(value: string | string[] | undefined): string {
  const raw = Array.isArray(value) ? value[0] ?? "" : value ?? "";
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

export default function RestoreExplorerPage() {
  // useSearchParams needs a Suspense boundary for static rendering.
  return (
    <Suspense
      fallback={
        <div className="state-box" role="status">
          <h1 className="state-box__title">Loading restore data...</h1>
        </div>
      }
    >
      <RestoreExplorer />
    </Suspense>
  );
}

function RestoreExplorer() {
  const params = useParams<{ namespace: string; name: string }>();
  const router = useAppRouter();
  const pathname = usePathname();
  const basePath = useBasePath();
  const searchParams = useSearchParams();
  const namespace = decodeParam(params?.namespace);
  const name = decodeParam(params?.name);

  const [plan, setPlan] = useState<HibernatePlan | null>(null);
  const [restore, setRestore] = useState<PlanRestoreResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [planError, setPlanError] = useState<ParsedApiError | null>(null);
  const [restoreError, setRestoreError] = useState<ParsedApiError | null>(null);
  const [refreshError, setRefreshError] = useState<ParsedApiError | null>(null);
  const [filter, setFilter] = useState<ResourceFilter>("all");
  const [query, setQuery] = useState("");
  const [dialog, setDialog] = useState<OpenedDialog<ChangeDialog> | null>(null);
  // Bumped on every open so a dialog reopened on fresh data starts clean instead of keeping its draft and error.
  const [dialogKey, setDialogKey] = useState(0);
  const [notice, setNotice] = useState<Notice | null>(null);
  const canUpdate = canUpdateRestore(useCurrentUser());

  const beginRequest = useLatestRequest();
  const loadedRef = useRef(false);

  // Resolves to the restore data it loaded, or null when the load failed or was superseded.
  const load = useCallback(
    async (background: boolean): Promise<PlanRestoreResponse | null> => {
      if (!namespace || !name) {
        return null;
      }
      const signal = beginRequest();
      if (background) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      const path = { params: { path: { namespace, name } }, signal };
      try {
        const client = createBrowserApiClient();
        const [planRes, restoreRes] = await Promise.all([
          client.GET("/api/v1/plans/{namespace}/{name}", path),
          client.GET("/api/v1/plans/{namespace}/{name}/restore", path),
        ]);
        if (signal.aborted) {
          return null;
        }
        if (planRes.error || !planRes.data) {
          // A missing plan has nothing to show; any other failed refresh keeps what is on screen.
          const parsed = parseApiError(planRes.error, planRes.response.status);
          if (background && loadedRef.current && parsed.status !== 404) {
            setRefreshError(parsed);
          } else {
            setPlan(null);
            setPlanError(parsed);
          }
          return null;
        }
        setPlan(planRes.data);
        setPlanError(null);
        if (restoreRes.error || !restoreRes.data) {
          const parsed = parseApiError(restoreRes.error, restoreRes.response.status);
          if (background && loadedRef.current && parsed.status !== 403 && parsed.status !== 404) {
            setRefreshError(parsed);
          } else {
            setRestore(null);
            setRestoreError(parsed);
          }
          return null;
        }
        setRestore(restoreRes.data);
        setRestoreError(null);
        setRefreshError(null);
        loadedRef.current = true;
        return restoreRes.data;
      } catch {
        if (signal.aborted) {
          return null;
        }
        const parsed: ParsedApiError = {
          status: 500,
          code: "network_error",
          message: "Unable to load restore data from the API server.",
        };
        if (background && loadedRef.current) {
          setRefreshError(parsed);
        } else {
          setRestoreError(parsed);
        }
        return null;
      } finally {
        if (!signal.aborted) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [namespace, name, beginRequest],
  );

  useEffect(() => {
    void load(false);
  }, [load]);

  const selection = useMemo(() => readExplorerSelection(new URLSearchParams(searchParams?.toString() ?? "")), [searchParams]);
  const select = useCallback(
    (next: ExplorerSelection) => router.replace(explorerSelectionHref(stripBasePath(pathname, basePath), next), { scroll: false }),
    [router, pathname, basePath],
  );

  const planHref = `/plans/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`;
  const breadcrumb = (
    <nav className="breadcrumb" aria-label="Breadcrumb">
      <AppLink href="/">Status Board</AppLink>
      <span>/</span>
      <span>{namespace}</span>
      <span>/</span>
      <AppLink href={planHref}>{name}</AppLink>
      <span>/</span>
      <span>Restore Data</span>
    </nav>
  );

  if (loading) {
    return (
      <div className="state-box" role="status">
        <h1 className="state-box__title">Loading restore data...</h1>
        <p className="state-box__message">
          Fetching the saved state for {namespace}/{name}.
        </p>
      </div>
    );
  }

  const failure = planError ?? restoreError;
  if (failure || !plan || !restore) {
    const notFound = planError?.status === 404;
    const described = restoreError && !planError ? describeRestoreLoadError(restoreError, { namespace, name }) : null;
    const retryable = described ? described.retryable : true;
    return (
      <div className="stack">
        {breadcrumb}
        <div className="state-box" role="alert">
          <h1 className="state-box__title">
            {notFound ? "HibernatePlan not found" : (described?.title ?? "Unable to load restore data")}
          </h1>
          <p className="state-box__message">
            {described?.message ?? failure?.message ?? "The restore data could not be loaded."}
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            {retryable ? (
              <button type="button" className="btn btn--primary" onClick={() => void load(false)}>
                Retry
              </button>
            ) : null}
            <AppLink href={planHref} className="btn">
              Back to plan
            </AppLink>
          </div>
        </div>
      </div>
    );
  }

  const planTimezone = plan.spec.schedule.timezone;
  const phase = plan.status.phase;
  const nextWakeUp = plan.controls?.nextWakeUp;
  const entryNames = new Set(restore.targets.map((t) => t.target));
  const missingTargets = plan.spec.targets.map((t) => t.name).filter((n) => !entryNames.has(n));

  const selectedTarget = restore.targets.find((t) => t.target === selection.target);
  const selectedResource = selectedTarget?.resources.find((r) => r.id === selection.resource);

  const availability = restoreChangeAvailability(plan.status.phase, canUpdate, plan.status.executions);
  const resourceVersion = restore.resourceVersion ?? "";

  function openDialog(next: ChangeDialog) {
    setNotice(null);
    setDialogKey((k) => k + 1);
    setDialog(openRestoreDialog(next, resourceVersion));
  }

  // Closes the open dialog and reopens the same change on freshly loaded data, with the version
  // that data carries. If the reload fails the dialog stays closed and the page shows why.
  async function reloadDialog(current: OpenedDialog<ChangeDialog>) {
    setDialog(null);
    const fresh = await load(true);
    if (fresh) {
      setDialogKey((k) => k + 1);
      setDialog(openRestoreDialog(current, fresh.resourceVersion ?? ""));
    }
  }

  async function exportTarget(target: string): Promise<ParsedApiError | null> {
    return downloadRestoreBackup(namespace, name, target);
  }

  async function exportFromPage(target: string) {
    setNotice(null);
    const error = await exportTarget(target);
    if (error) {
      setNotice({ kind: "error", text: `Couldn't export ${target}: ${error.message}` });
    }
  }

  // Sends one change with the resourceVersion that was current when its dialog opened. A stale one
  // is refused, and the dialog stays open with the reason. On success the page takes the data read after the write.
  async function applyChange(body: RestoreChangeBody, openedAt: string): Promise<ParsedApiError | null> {
    const outcome = await postRestoreChange(namespace, name, restoreChangeRequest(body, openedAt));
    if ("error" in outcome) {
      if (outcome.error.code === "restore_changed") {
        // Keep the dialog and its message; reload so reopening it works on the latest data.
        void load(true);
      }
      return outcome.error;
    }
    setRestore(outcome.data);
    setNotice({ kind: "success", text: describeRestoreChangeResult(body.op, body.target, body.resourceIds ?? []) });
    setDialog(null);
    if (body.op === "remove") {
      select({ target: body.target });
    }
    // The plan's wakeup readiness and phase may have moved too.
    void load(true);
    return null;
  }

  let detail;
  if (!selection.target) {
    detail = <p className="restore-explorer__empty">Select a target or a resource to see what is saved for it.</p>;
  } else if (!selectedTarget) {
    detail = (
      <p className="restore-explorer__empty">
        {missingTargets.includes(selection.target)
          ? NO_ENTRY_MESSAGE
          : `There is no restore data for ${selection.target}.`}
      </p>
    );
  } else if (selection.resource && !selectedResource) {
    detail = <p className="restore-explorer__empty">{selection.resource} is not in the saved data for {selectedTarget.target}.</p>;
  } else if (selectedResource) {
    detail = (
      <ResourceDetail
        target={selectedTarget}
        resource={selectedResource}
        planTimezone={planTimezone}
        actions={
          canUpdate ? (
            <ResourceActions
              availability={availability}
              targetInPlan={selectedTarget.inPlan}
              excluded={selectedResource.excluded}
              onToggleExcluded={() =>
                openDialog({
                  kind: "exclusion",
                  mode: selectedResource.excluded ? "include" : "exclude",
                  target: selectedTarget.target,
                  resource: selectedResource.id,
                })
              }
              onEditState={() => openDialog({ kind: "edit", target: selectedTarget.target, resource: selectedResource.id })}
              onRemove={() => openDialog({ kind: "remove", target: selectedTarget.target, resource: selectedResource.id })}
            />
          ) : undefined
        }
      />
    );
  } else {
    detail = (
      <TargetDetail
        target={selectedTarget}
        planTimezone={planTimezone}
        actions={
          <TargetActions
            canUpdate={canUpdate}
            availability={availability}
            targetInPlan={selectedTarget.inPlan}
            hasResources={selectedTarget.resources.length > 0}
            onExport={() => void exportFromPage(selectedTarget.target)}
            onImport={() => openDialog({ kind: "import", target: selectedTarget.target })}
            onChoose={() => openDialog({ kind: "choose", target: selectedTarget.target })}
          />
        }
      />
    );
  }

  function renderDialog() {
    if (!dialog) {
      return null;
    }
    const target = restore?.targets.find((t) => t.target === dialog.target);
    if (!target) {
      return null;
    }
    const close = () => setDialog(null);
    const apply = (body: RestoreChangeBody) => applyChange(body, dialog.resourceVersion);
    const shared = {
      availability,
      onBackup: () => exportTarget(target.target),
      onClose: close,
      onReload: () => void reloadDialog(dialog),
    };
    if (dialog.kind === "choose") {
      return <ChooseResourcesDialog {...shared} target={target} onApply={apply} />;
    }
    if (dialog.kind === "import") {
      return <ImportDialog {...shared} target={target} onApply={apply} />;
    }
    const resource = target.resources.find((r) => r.id === dialog.resource);
    if (!resource) {
      return null;
    }
    switch (dialog.kind) {
      case "exclusion":
        return (
          <ExclusionDialog {...shared} mode={dialog.mode} target={target.target} resourceId={resource.id} onApply={apply} />
        );
      case "edit":
        return <EditStateDialog {...shared} target={target.target} resource={resource} onApply={apply} />;
      case "remove":
        return (
          <RemoveResourceDialog
            {...shared}
            namespace={namespace}
            target={target.target}
            resourceId={resource.id}
            onApply={apply}
          />
        );
    }
  }

  return (
    <div className="stack">
      <div>
        {breadcrumb}
        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <h1 className="page-title">Restore Data: {name}</h1>
            <p className="page-subtitle">
              <RestoreSubtitle phase={phase} nextWakeUp={nextWakeUp} planTimezone={planTimezone} />
            </p>
            {restore.modifiedBy ? (
              <p className="field__hint" style={{ margin: "0.35rem 0 0" }}>
                Last changed in the console by {restore.modifiedBy}
                {restore.modifiedAt ? (
                  <>
                    ,{" "}
                    <TimezoneTimestamp iso={restore.modifiedAt} planTimezone={planTimezone} inline />
                  </>
                ) : null}
              </p>
            ) : null}
          </div>
          <div className="actions">
            <button type="button" className="btn btn--sm" disabled={refreshing} onClick={() => void load(true)}>
              {refreshing ? "Refreshing..." : "Refresh"}
            </button>
          </div>
        </div>
      </div>

      <RestoreChangeBanner canUpdate={canUpdate} />

      {notice ? (
        <div
          className={notice.kind === "success" ? "banner banner--success" : "banner banner--error"}
          role={notice.kind === "success" ? "status" : "alert"}
        >
          {notice.text}
        </div>
      ) : null}

      {refreshError ? (
        <div className="banner banner--error" role="alert">
          <strong>Refresh failed ({refreshError.status}): </strong>
          <span>{refreshError.message}</span> Showing the last loaded restore data.
        </div>
      ) : null}

      {restore.targets.length === 0 && missingTargets.length === 0 ? (
        <div className="state-box">
          <p className="state-box__message">{NO_ENTRY_MESSAGE}</p>
        </div>
      ) : (
        <div className="restore-explorer">
          <section className="panel restore-explorer__list" aria-labelledby="restore-tree-heading">
            <h2 id="restore-tree-heading" className="section-title">
              Targets &amp; resources
            </h2>
            <RestoreTreeControls filter={filter} query={query} onFilterChange={setFilter} onQueryChange={setQuery} />
            <RestoreTree
              targets={restore.targets}
              missingTargets={missingTargets}
              selection={selection}
              onSelect={select}
              filter={filter}
              query={query}
            />
          </section>
          <div className="panel restore-explorer__detail">{detail}</div>
        </div>
      )}

      <RestoreLegend />
      <Fragment key={dialogKey}>{renderDialog()}</Fragment>
    </div>
  );
}
