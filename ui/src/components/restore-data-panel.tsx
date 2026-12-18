"use client";

import { AppLink } from "@/components/app-link";
import { Fragment, useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type ParsedApiError,
  type PlanRestoreResponse,
  type RestoreResource,
} from "@/lib/api/types";
import { useLatestRequest } from "@/lib/hooks/latest-request";
import {
  buildRestoreView,
  describeRestoreLoadError,
  formatStateJson,
  summarizeResourceState,
} from "@/lib/views/restore-data";
import { explorerSelectionHref } from "@/lib/views/restore-explorer";
import { missedHelp } from "./restore-explorer/badges";
import { CopyJsonButton } from "./restore-explorer/copy-json-button";
import { StatusBadge } from "./status-badge";
import { TimezoneTimestamp } from "./timezone-timestamp";

interface PlanRef {
  namespace: string;
  name: string;
}

export interface RestoreDataViewProps {
  plan: PlanRef;
  planTimezone: string;
  loading: boolean;
  data: PlanRestoreResponse | null;
  error: ParsedApiError | null;
  refreshError?: ParsedApiError | null;
  onRetry?: () => void;
  /** Targets whose resource list starts open. */
  initiallyExpanded?: string[];
}

const COLUMN_COUNT = 7;

export function restoreExplorerPath(plan: PlanRef): string {
  return `/plans/${encodeURIComponent(plan.namespace)}/${encodeURIComponent(plan.name)}/restore`;
}

/** Renders restore data. RestoreDataPanel fetches it; this stays pure for tests. */
export function RestoreDataView({
  plan,
  planTimezone,
  loading,
  data,
  error,
  refreshError,
  onRetry,
  initiallyExpanded = [],
}: RestoreDataViewProps) {
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set(initiallyExpanded));
  const view = data ? buildRestoreView(data) : null;

  const toggle = (key: string) =>
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });

  let body: ReactNode;
  if (error) {
    const described = describeRestoreLoadError(error, plan);
    body = (
      <div className="banner banner--error" role="alert">
        <div className="row" style={{ justifyContent: "space-between" }}>
          <div>
            <strong>{described.title}</strong>
            <p style={{ margin: "0.25rem 0 0" }}>{described.message}</p>
          </div>
          {described.retryable && onRetry ? (
            <button type="button" className="btn btn--sm" onClick={onRetry}>
              Retry
            </button>
          ) : null}
        </div>
      </div>
    );
  } else if (!view) {
    body = loading ? (
      <div className="state-box" role="status" aria-live="polite">
        <p className="state-box__title">Loading restore data</p>
      </div>
    ) : null;
  } else if (view.isEmpty) {
    body = (
      <div className="state-box">
        <p className="state-box__message">No restore data yet. It is saved when the plan hibernates.</p>
      </div>
    );
  } else {
    body = (
      <div className="table-wrap">
        <table className="data-table">
          <thead>
            <tr>
              <th>Target</th>
              <th>Executor</th>
              <th>State</th>
              <th>Resources</th>
              <th>Captured At</th>
              <th>Cycle</th>
              <th>
                <span className="sr-only">Resources</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {view.targets.map((t) => {
              const isOpen = expanded.has(t.key);
              const rowId = `restore-resources-${t.key}`;
              return (
                <Fragment key={t.key}>
                  <tr>
                    <td>
                      <div className="row" style={{ gap: "0.35rem" }}>
                        <span className="mono">{t.target.target}</span>
                        {!t.target.inPlan ? <span className="tag tag--warn">Not in plan</span> : null}
                      </div>
                    </td>
                    <td>
                      {t.target.executor ? <span className="tag">{t.target.executor}</span> : <span className="muted">Unknown</span>}
                    </td>
                    <td>
                      <span title={t.state.hint}>
                        <StatusBadge status={t.state.badge} label={t.state.label} compact />
                      </span>
                    </td>
                    <td className="tabular-nums">
                      {t.resourceCount}
                      {t.excludedCount > 0 ? <span className="muted"> ({t.excludedCount} excluded)</span> : null}
                    </td>
                    <td>
                      <TimezoneTimestamp iso={t.target.capturedAt} planTimezone={planTimezone} />
                    </td>
                    <td>
                      {t.target.cycleId ? <span className="mono">{t.target.cycleId}</span> : <span className="muted">None</span>}
                    </td>
                    <td style={{ textAlign: "right" }}>
                      <button
                        type="button"
                        className="btn btn--sm"
                        aria-expanded={isOpen}
                        aria-controls={rowId}
                        disabled={t.resourceCount === 0}
                        onClick={() => toggle(t.key)}
                      >
                        {isOpen ? "Hide resources" : "Show resources"}
                      </button>
                    </td>
                  </tr>
                  {isOpen ? (
                    <tr id={rowId}>
                      <td colSpan={COLUMN_COUNT}>
                        <p className="field__hint" style={{ margin: "0 0 0.5rem" }}>
                          {t.state.hint}
                        </p>
                        <div className="stack" style={{ gap: "0.45rem" }}>
                          {t.target.resources.map((r) => (
                            <RestoreResourceItem
                              key={r.id}
                              resource={r}
                              planTimezone={planTimezone}
                              explorerHref={explorerSelectionHref(restoreExplorerPath(plan), {
                                target: t.target.target,
                                resource: r.id,
                              })}
                            />
                          ))}
                        </div>
                      </td>
                    </tr>
                  ) : null}
                </Fragment>
              );
            })}
          </tbody>
        </table>
      </div>
    );
  }

  const subtitle = view && !view.isEmpty
    ? `${view.totalResources} resource(s) across ${view.targets.length} target(s), saved at hibernation and restored at wakeup.`
    : "Resource state saved at hibernation and restored at wakeup.";

  return (
    <section className="panel" aria-labelledby="restore-data-heading">
      <div className="panel__header">
        <div>
          <h2 id="restore-data-heading" className="section-title" style={{ marginBottom: "0.2rem" }}>
            Restore Data
          </h2>
          <p className="page-subtitle" style={{ marginTop: 0 }}>
            {subtitle}
          </p>
        </div>
        <AppLink href={restoreExplorerPath(plan)} className="btn btn--sm">
          Open explorer
        </AppLink>
      </div>

      {refreshError && !error ? (
        <div className="banner banner--error" role="alert" style={{ marginBottom: "0.85rem" }}>
          <strong>Refresh failed ({refreshError.status}): </strong>
          <span>{refreshError.message}</span> Showing the last loaded restore data.
        </div>
      ) : null}

      {body}
    </section>
  );
}

function RestoreResourceItem({
  resource,
  planTimezone,
  explorerHref,
}: {
  resource: RestoreResource;
  planTimezone: string;
  explorerHref: string;
}) {
  const summary = summarizeResourceState(resource.state);
  const json = formatStateJson(resource.state);

  return (
    <div style={{ padding: "0.5rem 0.65rem", background: "var(--bg-subtle)", borderRadius: "var(--radius-sm)" }}>
      <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.35rem" }}>
        <AppLink href={explorerHref} className="mono" style={{ overflowWrap: "anywhere" }}>
          {resource.id}
        </AppLink>
        <div className="row" style={{ gap: "0.35rem", fontSize: "0.78rem" }}>
          {resource.excluded ? <span className="tag tag--warn">Excluded from wakeup</span> : null}
          {resource.staleCount > 0 ? (
            <span className="tag tag--error" title={missedHelp(resource.staleCount)}>
              Stale ({resource.staleCount})
            </span>
          ) : null}
          <span className="muted">Reported</span>
          <TimezoneTimestamp iso={resource.lastReportedAt} planTimezone={planTimezone} inline />
        </div>
      </div>

      {summary.fields.length > 0 ? (
        <dl className="detail-list">
          {summary.fields.map((f) => (
            <Fragment key={f.key}>
              <dt className="mono">{f.key}</dt>
              <dd className="mono">{f.value}</dd>
            </Fragment>
          ))}
        </dl>
      ) : (
        <p className="muted" style={{ margin: 0, fontSize: "0.85rem" }}>
          No saved fields.
        </p>
      )}

      <details style={{ marginTop: "0.4rem" }}>
        <summary className="field__hint" style={{ cursor: "pointer" }}>
          Full state (JSON){summary.hiddenCount > 0 ? `, ${summary.hiddenCount} more field(s)` : ""}
        </summary>
        <div className="actions" style={{ margin: "0.4rem 0" }}>
          <CopyJsonButton text={json} />
        </div>
        <pre className="yaml-block">
          <code>{json}</code>
        </pre>
      </details>
    </div>
  );
}

export interface RestoreDataPanelProps {
  namespace: string;
  name: string;
  planTimezone: string;
  /** Changes whenever the page reloads the plan; each change refetches restore data. */
  refreshKey: number;
}

/** Loads GET /api/v1/plans/{namespace}/{name}/restore and renders it. */
export function RestoreDataPanel({ namespace, name, planTimezone, refreshKey }: RestoreDataPanelProps) {
  const [data, setData] = useState<PlanRestoreResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const [refreshError, setRefreshError] = useState<ParsedApiError | null>(null);
  const beginRequest = useLatestRequest();
  const dataRef = useRef<PlanRestoreResponse | null>(null);
  useEffect(() => {
    dataRef.current = data;
  }, [data]);

  const load = useCallback(async () => {
    const signal = beginRequest();
    const background = dataRef.current !== null;
    if (!background) {
      setLoading(true);
    }
    // A failed refresh keeps the last good data on screen.
    const fail = (parsed: ParsedApiError) => {
      if (background && parsed.status !== 403 && parsed.status !== 404) {
        setRefreshError(parsed);
        return;
      }
      setData(null);
      setError(parsed);
    };
    try {
      const client = createBrowserApiClient();
      const { data: body, error: apiErr, response } = await client.GET(
        "/api/v1/plans/{namespace}/{name}/restore",
        { params: { path: { namespace, name } }, signal },
      );
      if (signal.aborted) {
        return;
      }
      if (apiErr || !body) {
        fail(parseApiError(apiErr, response.status));
        return;
      }
      setData(body);
      setError(null);
      setRefreshError(null);
    } catch {
      if (signal.aborted) {
        return;
      }
      fail({ status: 500, code: "network_error", message: "Unable to load restore data from the API server." });
    } finally {
      if (!signal.aborted) {
        setLoading(false);
      }
    }
  }, [namespace, name, beginRequest]);

  useEffect(() => {
    void load();
  }, [load, refreshKey]);

  return (
    <RestoreDataView
      plan={{ namespace, name }}
      planTimezone={planTimezone}
      loading={loading}
      data={data}
      error={error}
      refreshError={refreshError}
      onRetry={() => {
        setError(null);
        void load();
      }}
    />
  );
}
