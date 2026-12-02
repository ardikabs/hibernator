"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { createBrowserApiClient } from "@/lib/api/client";
import { parseApiError, type HibernatePlan, type ParsedApiError } from "@/lib/api/types";
import { createCoalescer } from "@/lib/hooks/coalescer";
import { useLatestRequest } from "@/lib/hooks/latest-request";
import { isFleetEventRelevantToPlan } from "@/lib/views/plan-detail";
import { downloadYamlFile, exportHibernatePlanYaml } from "@/lib/yaml/export";
import { useFleetEvents } from "@/components/fleet-events-context";
import { LiveLogViewer } from "@/components/live-log-viewer";
import { formatGitOpsTool, OwnershipBadge } from "@/components/ownership-badge";
import {
  canLiveTailExecution,
  PlanDagView,
  resolveExecutionLogId,
} from "@/components/plan-dag-view";
import { formatReadinessLabel, ReadinessPanel } from "@/components/readiness-panel";
import { StatusBadge } from "@/components/status-badge";
import { TimezoneTimestamp } from "@/components/timezone-timestamp";

function decodeParam(value: string | string[] | undefined): string {
  const raw = Array.isArray(value) ? value[0] ?? "" : value ?? "";
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

export default function PlanDetailPage() {
  const params = useParams<{ namespace: string; name: string }>();
  const router = useRouter();
  const namespace = decodeParam(params?.namespace);
  const name = decodeParam(params?.name);

  const { revision, lastEvent } = useFleetEvents();

  const [plan, setPlan] = useState<HibernatePlan | null>(null);
  // loading covers only the first fetch, when there is no plan to show yet.
  // Later fetches set refreshing and keep the page mounted, so LiveLogViewer
  // keeps its SSE connection and buffered logs.
  const [loading, setLoading] = useState<boolean>(true);
  const [refreshing, setRefreshing] = useState<boolean>(false);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const [refreshError, setRefreshError] = useState<ParsedApiError | null>(null);
  const [actionError, setActionError] = useState<ParsedApiError | null>(null);

  const [selectedExecutionId, setSelectedExecutionId] = useState<string | undefined>(undefined);
  const [selectedTargetName, setSelectedTargetName] = useState<string | undefined>(undefined);

  const [confirmDelete, setConfirmDelete] = useState<boolean>(false);
  const [deleting, setDeleting] = useState<boolean>(false);
  const [showYaml, setShowYaml] = useState<boolean>(false);
  const [copyFeedback, setCopyFeedback] = useState<string>("");

  // Fleet events can arrive in bursts while a plan runs; only the newest
  // request may write state, so a slow older response cannot overwrite it.
  const requestSeqRef = useRef(0);
  // Read through a ref so neither loadPlan nor the event effect re-runs on every plan update.
  const planRef = useRef<HibernatePlan | null>(null);
  useEffect(() => {
    planRef.current = plan;
  }, [plan]);

  const beginRequest = useLatestRequest();

  const loadPlan = useCallback(
    async (mode: "initial" | "background" = "initial") => {
      if (!namespace || !name) {
        return;
      }
      const seq = ++requestSeqRef.current;
      // Starting a request aborts the one it supersedes, so a burst of refreshes
      // leaves one request in flight instead of one per event.
      const signal = beginRequest();
      const background = mode === "background";
      if (background) {
        setRefreshing(true);
      } else {
        setLoading(true);
        setError(null);
      }

      // A failed background refresh keeps the last good plan on screen, unless
      // the plan is gone (404), which the not-found view must report.
      const fail = (parsed: ParsedApiError) => {
        if (background && planRef.current && parsed.status !== 404) {
          setRefreshError(parsed);
          return;
        }
        setPlan(null);
        setError(parsed);
      };

      try {
        const client = createBrowserApiClient();
        const { data, error: apiErr, response } = await client.GET(
          "/api/v1/plans/{namespace}/{name}",
          {
            params: { path: { namespace, name } },
            signal,
          },
        );
        if (seq !== requestSeqRef.current) {
          return;
        }
        if (apiErr || !data) {
          fail(parseApiError(apiErr, response.status));
          return;
        }
        setPlan(data);
        setError(null);
        setRefreshError(null);

        // Auto-select a live execution if none is manually selected yet.
        setSelectedExecutionId((current) => {
          if (current) {
            return current;
          }
          const running = (data.status.executions ?? []).find(
            (e) => e.state === "Running" && canLiveTailExecution(data, resolveExecutionLogId(e)),
          );
          const autoId = resolveExecutionLogId(running);
          if (autoId && running) {
            setSelectedTargetName(running.target);
            return autoId;
          }
          return undefined;
        });
      } catch {
        // An aborted request was superseded or the page unmounted; neither is a failure.
        if (signal.aborted || seq !== requestSeqRef.current) {
          return;
        }
        fail({
          status: 500,
          code: "network_error",
          message: "Unable to load HibernatePlan from the API server.",
        });
      } finally {
        if (seq === requestSeqRef.current) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [namespace, name, beginRequest],
  );

  useEffect(() => {
    void loadPlan("initial");
  }, [loadPlan]);

  // Events arrive in bursts while a plan executes; only the state after the last
  // one is worth fetching. The task reads loadPlan through a ref so the
  // coalescer, and the timer it holds, survives re-renders.
  const loadPlanRef = useRef(loadPlan);
  useEffect(() => {
    loadPlanRef.current = loadPlan;
  }, [loadPlan]);
  const [refreshCoalescer] = useState(() => createCoalescer(() => void loadPlanRef.current("background"), 150));
  useEffect(() => () => refreshCoalescer.cancel(), [refreshCoalescer]);

  // The provider outlives this page, so revision is already non-zero after
  // navigation; only events that arrive after mount should trigger a refresh.
  const handledRevisionRef = useRef(revision);

  useEffect(() => {
    if (revision === handledRevisionRef.current) {
      return;
    }
    handledRevisionRef.current = revision;
    const targets = planRef.current?.spec.targets ?? [];
    if (!isFleetEventRelevantToPlan(lastEvent, { namespace, name }, targets)) {
      return;
    }
    refreshCoalescer.schedule();
    // Only a new event (revision) should trigger a refresh; lastEvent changes with it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [revision]);

  const exportedYaml = useMemo(() => {
    if (!plan) {
      return "";
    }
    return exportHibernatePlanYaml(plan);
  }, [plan]);

  async function handleCopyYaml() {
    if (!exportedYaml) {
      return;
    }
    try {
      await navigator.clipboard.writeText(exportedYaml);
      setCopyFeedback("Copied YAML to clipboard.");
      window.setTimeout(() => setCopyFeedback(""), 2500);
    } catch {
      setCopyFeedback("Clipboard access denied. Use Download YAML instead.");
    }
  }

  async function handleDelete() {
    if (!plan || !plan.ownership.editable) {
      return;
    }
    setActionError(null);
    setDeleting(true);
    try {
      const client = createBrowserApiClient();
      const { error: apiErr, response } = await client.DELETE(
        "/api/v1/plans/{namespace}/{name}",
        {
          params: {
            path: {
              namespace: plan.metadata.namespace,
              name: plan.metadata.name,
            },
          },
        },
      );
      if (apiErr || !response.ok) {
        setActionError(parseApiError(apiErr, response.status));
        return;
      }
      router.push("/");
    } catch {
      setActionError({
        status: 500,
        code: "network_error",
        message: "Failed to delete HibernatePlan due to a network error.",
      });
    } finally {
      setDeleting(false);
      setConfirmDelete(false);
    }
  }

  if (loading) {
    return (
      <div className="state-box" role="status">
        <h1 className="state-box__title">Loading HibernatePlan...</h1>
        <p className="state-box__message">
          Fetching status, wakeup readiness, and execution details for {namespace}/{name}.
        </p>
      </div>
    );
  }

  if (error || !plan) {
    const isNotFound = error?.status === 404;
    return (
      <div className="stack">
        <nav className="breadcrumb" aria-label="Breadcrumb">
          <Link href="/">Status Board</Link>
          <span>/</span>
          <span>{namespace}</span>
          <span>/</span>
          <span>{name}</span>
        </nav>
        <div className="state-box" role="alert">
          <h1 className="state-box__title">
            {isNotFound ? "HibernatePlan not found" : "Unable to load HibernatePlan"}
          </h1>
          <p className="state-box__message">
            {error?.message ?? "The requested HibernatePlan could not be loaded."}
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button
              type="button"
              className="btn btn--primary"
              onClick={() => void loadPlan("initial")}
            >
              Retry
            </button>
            <Link href="/" className="btn">
              Back to Status Board
            </Link>
          </div>
        </div>
      </div>
    );
  }

  const editable = plan.ownership.editable;
  const planTimezone = plan.spec.schedule.timezone;
  const exceptionHref = `/exceptions/new?namespace=${encodeURIComponent(plan.metadata.namespace)}&plan=${encodeURIComponent(plan.metadata.name)}`;
  const editHref = `/plans/${encodeURIComponent(plan.metadata.namespace)}/${encodeURIComponent(plan.metadata.name)}/edit`;
  const phase = plan.status.phase ?? "Pending";
  const exceptions = plan.status.exceptionReferences ?? [];

  return (
    <div className="stack">
      <div>
        <nav className="breadcrumb" aria-label="Breadcrumb">
          <Link href="/">Status Board</Link>
          <span>/</span>
          <span>{plan.metadata.namespace}</span>
          <span>/</span>
          <span>{plan.metadata.name}</span>
        </nav>

        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <div className="row" style={{ gap: "0.6rem", marginBottom: "0.35rem" }}>
              <h1 className="page-title">{plan.metadata.name}</h1>
              <StatusBadge status={phase} />
              <StatusBadge
                status={plan.readiness.status}
                label={formatReadinessLabel(plan.readiness.status)}
              />
              <OwnershipBadge ownership={plan.ownership} showReference />
            </div>
            <p className="page-subtitle">
              Namespace <span className="mono">{plan.metadata.namespace}</span>, timezone{" "}
              <span className="mono">{planTimezone}</span>
              {plan.spec.suspend ? " (Suspended)" : ""}
              {plan.status.lastTransitionTime ? (
                <>
                  {" "}
                  | Last transition:{" "}
                  <TimezoneTimestamp
                    iso={plan.status.lastTransitionTime}
                    planTimezone={planTimezone}
                    inline
                  />
                </>
              ) : null}
            </p>
          </div>

          <div className="actions">
            <button
              type="button"
              className="btn btn--sm"
              disabled={refreshing}
              onClick={() => void loadPlan("background")}
            >
              {refreshing ? "Refreshing..." : "Refresh"}
            </button>
            <Link href={exceptionHref} className="btn btn--primary btn--sm">
              Create ScheduleException
            </Link>
            {editable ? (
              <Link href={editHref} className="btn btn--sm">
                Edit Plan
              </Link>
            ) : (
              <button
                type="button"
                className="btn btn--sm"
                disabled
                title={plan.ownership.reason}
              >
                Edit Plan
              </button>
            )}
            <button type="button" className="btn btn--sm" onClick={handleCopyYaml}>
              Copy YAML
            </button>
            <button
              type="button"
              className="btn btn--sm"
              onClick={() => downloadYamlFile(`${plan.metadata.name}.yaml`, exportedYaml)}
            >
              Download YAML
            </button>
            {confirmDelete ? (
              <>
                <button
                  type="button"
                  className="btn btn--danger btn--sm"
                  disabled={!editable || deleting}
                  onClick={handleDelete}
                >
                  {deleting ? "Deleting..." : "Confirm Delete"}
                </button>
                <button
                  type="button"
                  className="btn btn--sm"
                  disabled={deleting}
                  onClick={() => setConfirmDelete(false)}
                >
                  Cancel
                </button>
              </>
            ) : (
              <button
                type="button"
                className="btn btn--danger btn--sm"
                disabled={!editable || deleting}
                title={!editable ? plan.ownership.reason : "Delete this HibernatePlan"}
                onClick={() => setConfirmDelete(true)}
              >
                Delete Plan
              </button>
            )}
          </div>
        </div>
        {copyFeedback ? (
          <div className="field__hint" style={{ marginTop: "0.4rem" }}>
            {copyFeedback}
          </div>
        ) : null}
      </div>

      {!editable ? (
        <div className="banner banner--warning" role="status" data-gitops-readonly="true">
          Managed by {formatGitOpsTool(plan.ownership.tool)}
          {plan.ownership.reference ? ` (${plan.ownership.reference})` : ""}. Direct edits are
          disabled to prevent GitOps drift. You can still create a ScheduleException targeting this
          plan.
        </div>
      ) : null}

      {refreshError ? (
        <div className="banner banner--error" role="alert">
          <strong>Refresh failed ({refreshError.status}): </strong>
          <span>{refreshError.message}</span> Showing the last loaded state.
        </div>
      ) : null}

      {actionError && actionError.status === 409 ? (
        <div className="banner banner--error" role="alert" data-conflict-error="true">
          <strong>409 Conflict: </strong>
          <span>{actionError.message}</span>
          {actionError.ownership ? (
            <div style={{ marginTop: "0.35rem" }}>
              Ownership: {formatGitOpsTool(actionError.ownership.tool)}
              {actionError.ownership.reference ? ` (${actionError.ownership.reference})` : ""}
              {actionError.ownership.reason ? `. ${actionError.ownership.reason}` : ""}
            </div>
          ) : null}
        </div>
      ) : null}

      {actionError && actionError.status !== 409 ? (
        <div className="banner banner--error" role="alert">
          <strong>Error ({actionError.status}): </strong>
          <span>{actionError.message}</span>
        </div>
      ) : null}

      {plan.status.errorMessage ? (
        <div className="banner banner--error" role="alert">
          <strong>Plan Error: </strong>
          <span>{plan.status.errorMessage}</span>
        </div>
      ) : null}

      {/* Schedule & Active Exceptions Summary */}
      <section className="panel" aria-labelledby="schedule-summary-heading">
        <div className="panel__header">
          <h2 id="schedule-summary-heading" className="section-title" style={{ margin: 0 }}>
            Schedule & Active Exceptions
          </h2>
          <div className="row">
            <span className="tag">Timezone: {planTimezone}</span>
            <span className="tag">Mode: {plan.spec.behavior?.mode ?? "Strict"}</span>
            {plan.spec.behavior?.retries !== undefined ? (
              <span className="tag tabular-nums">Retries: {plan.spec.behavior.retries}</span>
            ) : null}
            {plan.spec.suspend ? <span className="tag tag--warn">Suspended</span> : null}
          </div>
        </div>

        <div className="grid-2">
          <div>
            <h3 style={{ margin: "0 0 0.5rem", fontSize: "0.88rem", color: "var(--text-secondary)" }}>
              Base Off-Hours Windows
            </h3>
            {plan.spec.schedule.offHours.length === 0 ? (
              <p className="muted" style={{ margin: 0, fontSize: "0.85rem" }}>
                No off-hours windows configured.
              </p>
            ) : (
              <div className="stack" style={{ gap: "0.45rem" }}>
                {plan.spec.schedule.offHours.map((win, idx) => (
                  <div
                    key={idx}
                    className="row"
                    style={{
                      justifyContent: "space-between",
                      padding: "0.45rem 0.65rem",
                      background: "var(--bg-subtle)",
                      borderRadius: "var(--radius-sm)",
                    }}
                  >
                    <span className="mono">
                      {win.start} to {win.end}
                    </span>
                    <span className="tag">{win.daysOfWeek.join(", ")}</span>
                  </div>
                ))}
              </div>
            )}
          </div>

          <div>
            <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.5rem" }}>
              <h3 style={{ margin: 0, fontSize: "0.88rem", color: "var(--text-secondary)" }}>
                Referenced ScheduleExceptions ({exceptions.length})
              </h3>
              <Link href={exceptionHref} className="btn btn--sm">
                Add Exception
              </Link>
            </div>
            {exceptions.length === 0 ? (
              <p className="muted" style={{ margin: 0, fontSize: "0.85rem" }}>
                No active or pending ScheduleExceptions referenced by this plan.
              </p>
            ) : (
              <div className="stack" style={{ gap: "0.45rem" }}>
                {exceptions.map((ex) => (
                  <div
                    key={ex.name}
                    style={{
                      padding: "0.5rem 0.65rem",
                      background: "var(--bg-subtle)",
                      borderRadius: "var(--radius-sm)",
                    }}
                  >
                    <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.25rem" }}>
                      <Link
                        href={`/exceptions/${encodeURIComponent(plan.metadata.namespace)}/${encodeURIComponent(ex.name)}/edit`}
                        className="mono"
                      >
                        {ex.name}
                      </Link>
                      <div className="row" style={{ gap: "0.35rem" }}>
                        <span className="tag">{ex.type}</span>
                        <StatusBadge status={ex.state} compact />
                      </div>
                    </div>
                    <div style={{ fontSize: "0.78rem" }} className="row">
                      <TimezoneTimestamp iso={ex.validFrom} planTimezone={planTimezone} inline />
                      <span className="muted">to</span>
                      <TimezoneTimestamp iso={ex.validUntil} planTimezone={planTimezone} inline />
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      </section>

      {/* F5 Wakeup Readiness */}
      <ReadinessPanel readiness={plan.readiness} planTimezone={planTimezone} />

      {/* F4 Stage/DAG Execution View & Recent History */}
      <PlanDagView
        plan={plan}
        selectedExecutionId={selectedExecutionId}
        onSelectExecution={(execId, targetName) => {
          setSelectedExecutionId(execId);
          setSelectedTargetName(targetName);
        }}
      />

      {/* F4 Live Runner Logs */}
      <LiveLogViewer
        namespace={plan.metadata.namespace}
        planName={plan.metadata.name}
        executionId={selectedExecutionId}
        targetName={selectedTargetName}
      />

      {/* Collapsible YAML Export Preview */}
      <section className="panel" aria-labelledby="yaml-export-heading">
        <div className="panel__header" style={{ marginBottom: showYaml ? "0.75rem" : 0 }}>
          <div>
            <h2 id="yaml-export-heading" className="section-title" style={{ margin: 0 }}>
              GitOps YAML Manifest
            </h2>
            <p className="field__hint" style={{ margin: "0.2rem 0 0" }}>
              Clean HibernatePlan YAML suitable for GitOps repositories or kubectl apply.
            </p>
          </div>
          <div className="actions">
            <button
              type="button"
              className="btn btn--sm"
              onClick={() => setShowYaml((prev) => !prev)}
            >
              {showYaml ? "Hide YAML" : "Show YAML"}
            </button>
            <button type="button" className="btn btn--sm" onClick={handleCopyYaml}>
              Copy YAML
            </button>
            <button
              type="button"
              className="btn btn--sm"
              onClick={() => downloadYamlFile(`${plan.metadata.name}.yaml`, exportedYaml)}
            >
              Download YAML
            </button>
          </div>
        </div>
        {showYaml ? (
          <pre className="yaml-block">
            <code>{exportedYaml}</code>
          </pre>
        ) : null}
      </section>
    </div>
  );
}
