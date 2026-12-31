"use client";

import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type MouseEvent } from "react";
import { AppLink } from "@/components/app-link";
import { useBasePath } from "@/components/base-path-context";
import { Combobox } from "@/components/combobox";
import { FilterBar, FilterField } from "@/components/filter-bar";
import { PaginationBar } from "@/components/pagination-bar";
import { SignInAgainButton } from "@/components/sign-out-button";
import { TimezoneTimestamp } from "@/components/timezone-timestamp";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type AuditEntry,
  type AuditExportFormat,
  type AuditListResponse,
  type AuditOutcome,
  type AuditResourceKind,
  type AuditSource,
  type ParsedApiError,
} from "@/lib/api/types";
import { getClientAuthMode } from "@/lib/auth/client-mode";
import { refreshSession } from "@/lib/auth/refresh-client";
import { guardedReload } from "@/lib/auth/reload-guard";
import { useCurrentUserState } from "@/lib/auth/use-current-user";
import { facetOptions } from "@/lib/forms/combobox";
import { useDebouncedValue, useLatestRequest } from "@/lib/hooks/latest-request";
import {
  AUDIT_DEFAULT_PAGE_SIZE,
  AUDIT_OUTCOMES,
  AUDIT_RESOURCE_KINDS,
  AUDIT_SOURCES,
  AUDIT_TIME_RANGES,
  DEFAULT_AUDIT_FILTERS,
  auditOutcomeLabel,
  auditOutcomeTone,
  auditResourceHref,
  auditSourceFilterLabel,
  auditSourceLabel,
  buildAuditExportHref,
  buildAuditQueryParams,
  canReadAudit,
  formatAuditStoreSummary,
  formatWebhookCaptureSummary,
  hasActiveAuditFilters,
  isDeletedAuditEntry,
  parseAuditDownloadFilename,
  type AuditFilters,
  type AuditTimeRange,
} from "@/lib/views/audit";
import type { PageSizeOption } from "@/lib/views/pagination";

function formatResourceTarget(entry: AuditEntry): string {
  const parts: string[] = [];
  if (entry.resourceKind) {
    parts.push(entry.resourceKind);
  }
  if (entry.namespace && entry.name) {
    parts.push(`${entry.namespace}/${entry.name}`);
  } else if (entry.name) {
    parts.push(entry.name);
  } else if (entry.namespace) {
    parts.push(entry.namespace);
  }
  return parts.join(" ");
}

function AuditResourceCell({ entry }: { entry: AuditEntry }) {
  const href = auditResourceHref(entry);
  const deleted = isDeletedAuditEntry(entry);
  const objectLabel =
    entry.namespace && entry.name
      ? `${entry.namespace}/${entry.name}`
      : entry.name || entry.namespace || "";

  if (!entry.resourceKind && !objectLabel) {
    return <span className="muted">Cluster-wide</span>;
  }

  return (
    <div className="audit-resource">
      {entry.resourceKind ? <span className="tag">{entry.resourceKind}</span> : null}
      {objectLabel ? (
        href ? (
          <AppLink href={href} className="audit-resource__link mono">
            {objectLabel}
          </AppLink>
        ) : (
          <span className="audit-resource__static mono">{objectLabel}</span>
        )
      ) : null}
      {deleted && objectLabel ? <span className="tag">Deleted</span> : null}
    </div>
  );
}

export default function AuditTrailPage() {
  const basePath = useBasePath();
  const currentUser = useCurrentUserState();
  const beginRequest = useLatestRequest();

  const explicitlyDenied =
    !currentUser.loading && currentUser.data !== null && !canReadAudit(currentUser.data);
  const canQueryAudit = !currentUser.loading && !explicitlyDenied;

  const [filters, setFilters] = useState<AuditFilters>(DEFAULT_AUDIT_FILTERS);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState<PageSizeOption>(AUDIT_DEFAULT_PAGE_SIZE);
  const [data, setData] = useState<AuditListResponse | null>(null);
  const [loading, setLoading] = useState(canQueryAudit);
  const [refreshing, setRefreshing] = useState(false);
  const [exportingFormat, setExportingFormat] = useState<AuditExportFormat | null>(null);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const [errorContext, setErrorContext] = useState<"load" | "export">("load");
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({});

  const debouncedSearch = useDebouncedValue(filters.search.trim(), 300);

  const currentUserErrorRef = useRef(currentUser.error);
  currentUserErrorRef.current = currentUser.error;
  const currentUserRetry = currentUser.retry;

  const effectiveFilters = useMemo<AuditFilters>(
    () => ({
      search: debouncedSearch,
      source: filters.source,
      outcome: filters.outcome,
      resourceKind: filters.resourceKind,
      namespace: filters.namespace,
      range: filters.range,
    }),
    [
      debouncedSearch,
      filters.source,
      filters.outcome,
      filters.resourceKind,
      filters.namespace,
      filters.range,
    ],
  );

  const prevDebouncedSearchRef = useRef(debouncedSearch);
  useEffect(() => {
    if (prevDebouncedSearchRef.current !== debouncedSearch) {
      prevDebouncedSearchRef.current = debouncedSearch;
      setPage(1);
    }
  }, [debouncedSearch]);

  useEffect(() => {
    setExpandedIds((prev) => (Object.keys(prev).length === 0 ? prev : {}));
  }, [effectiveFilters, page, pageSize]);

  const loadAudit = useCallback(
    async (isBackground = false) => {
      if (!canQueryAudit) {
        return;
      }
      const signal = beginRequest();
      if (isBackground) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }

      const query = buildAuditQueryParams(effectiveFilters, {
        limit: pageSize,
        offset: (page - 1) * pageSize,
      });

      try {
        const client = createBrowserApiClient();
        const result = await client.getAudit(query, { signal });
        if (signal.aborted) {
          return;
        }
        if (result.error || !result.data) {
          setErrorContext("load");
          setError(parseApiError(result.error, result.response.status));
          return;
        }
        if (result.data.items.length === 0 && result.data.total > 0 && page > 1) {
          const maxPage = Math.max(1, Math.ceil(result.data.total / pageSize));
          setError(null);
          setPage(maxPage < page ? maxPage : 1);
          return;
        }
        setData(result.data);
        setError(null);
        if (currentUserErrorRef.current) {
          currentUserRetry();
        }
      } catch {
        if (signal.aborted) {
          return;
        }
        setErrorContext("load");
        setError({
          status: 0,
          code: "network_error",
          message: "Unable to reach the audit trail endpoint. Check connectivity and retry.",
        });
      } finally {
        if (!signal.aborted) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [beginRequest, canQueryAudit, currentUserRetry, effectiveFilters, page, pageSize],
  );

  useEffect(() => {
    if (!canQueryAudit) {
      return;
    }
    void loadAudit(data !== null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [canQueryAudit, loadAudit]);

  const namespaceOptions = useMemo(
    () => facetOptions(data?.facets.namespaces ?? [], "All namespaces"),
    [data?.facets.namespaces],
  );

  const hasFilters = hasActiveAuditFilters(filters);
  const hasNarrowingFilters =
    filters.search.trim() !== "" ||
    filters.source !== "" ||
    filters.outcome !== "" ||
    filters.resourceKind !== "" ||
    filters.namespace !== "";
  const activeRangeLabel =
    AUDIT_TIME_RANGES.find((option) => option.value === filters.range)?.label ?? filters.range;

  function updateFilter<K extends keyof AuditFilters>(key: K, value: AuditFilters[K]) {
    setFilters((prev) => ({ ...prev, [key]: value }));
    if (key !== "search") {
      setPage(1);
    }
  }

  function resetFilters() {
    setFilters(DEFAULT_AUDIT_FILTERS);
    setPage(1);
  }

  function handleRetry() {
    if (currentUser.error) {
      currentUser.retry();
    }
    void loadAudit(data !== null);
  }

  async function handleExport(format: AuditExportFormat) {
    if (exportingFormat !== null) {
      return;
    }
    setExportingFormat(format);
    const href = buildAuditExportHref(effectiveFilters, format, basePath, new Date());
    try {
      let res = await fetch(href, { credentials: "same-origin" });
      if (res.status === 401) {
        if (getClientAuthMode() === "auth-proxy") {
          guardedReload();
        } else {
          const refreshed = await refreshSession();
          if (refreshed.ok) {
            res = await fetch(href, { credentials: "same-origin" });
          }
        }
      }
      if (!res.ok) {
        let body: unknown = null;
        try {
          body = await res.json();
        } catch {
          // Non-JSON error body; parseApiError supplies a fallback message.
        }
        setErrorContext("export");
        setError(parseApiError(body, res.status));
        return;
      }

      const blob = await res.blob();
      const filename = parseAuditDownloadFilename(
        res.headers.get("content-disposition"),
        `hibernator-audit.${format}`,
      );
      const url = URL.createObjectURL(blob);
      try {
        const link = document.createElement("a");
        link.href = url;
        link.download = filename;
        link.style.display = "none";
        document.body.appendChild(link);
        link.click();
        link.remove();
      } finally {
        URL.revokeObjectURL(url);
      }
      if (errorContext === "export") {
        setError(null);
      }
    } catch {
      setErrorContext("export");
      setError({
        status: 0,
        code: "network_error",
        message: "Unable to reach the audit export endpoint. Check connectivity and retry.",
      });
    } finally {
      setExportingFormat(null);
    }
  }

  function toggleRow(id: string) {
    setExpandedIds((prev) => {
      if (prev[id]) {
        const next = { ...prev };
        delete next[id];
        return next;
      }
      return { ...prev, [id]: true };
    });
  }

  function handleRowClick(event: MouseEvent<HTMLTableRowElement>, id: string) {
    const target = event.target as HTMLElement | null;
    if (target?.closest("a, button, input, select, textarea")) {
      return;
    }
    if (typeof window !== "undefined" && window.getSelection()?.toString()) {
      return;
    }
    toggleRow(id);
  }

  if (currentUser.loading) {
    return (
      <div className="stack">
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Checking audit permissions...</p>
          <p className="state-box__message">
            Verifying your role permissions before loading the cluster-wide audit trail.
          </p>
        </div>
      </div>
    );
  }

  if (explicitlyDenied || error?.status === 403) {
    return (
      <section className="panel audit-restricted" aria-labelledby="audit-restricted-heading">
        <h1 id="audit-restricted-heading" className="audit-restricted__title">
          Audit Trail access restricted
        </h1>
        <p className="audit-restricted__body">
          Viewing and exporting the cluster-wide audit trail requires the{" "}
          <code>audit:get</code> Casbin permission, which is granted to{" "}
          <code>role:auditor</code> and <code>role:admin</code> and excluded from{" "}
          <code>role:readonly</code>.
        </p>
        {currentUser.data?.subject ? (
          <p className="audit-restricted__meta muted">
            Signed in as <code className="mono">{currentUser.data.subject}</code>.
          </p>
        ) : null}
        <div className="actions">
          <AppLink href="/" className="btn btn--primary">
            Back to Status Board
          </AppLink>
        </div>
      </section>
    );
  }

  const items = data?.items ?? [];

  return (
    <div className="stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">Audit Trail</h1>
          <p className="page-subtitle">
            Unified record of mutating Web Console actions, authorization denials, and direct
            Kubernetes API writes.
          </p>
          {data?.store ? (
            <div className="audit-meta" aria-label="Audit storage and capture status">
              <span className="audit-meta__pill">{formatAuditStoreSummary(data.store)}</span>
              <span
                className={`audit-meta__pill ${
                  data.store.webhookCaptureEnabled
                    ? "audit-meta__pill--active"
                    : "audit-meta__pill--warn"
                }`}
              >
                <span className="audit-meta__dot" aria-hidden="true" />
                <span>{formatWebhookCaptureSummary(data.store)}</span>
              </span>
            </div>
          ) : null}
        </div>

        <div className="actions">
          <button
            type="button"
            className="btn"
            onClick={() => void loadAudit(true)}
            disabled={loading || refreshing}
          >
            {refreshing ? "Refreshing..." : "Refresh"}
          </button>
          <button
            type="button"
            className="btn"
            onClick={() => void handleExport("csv")}
            disabled={exportingFormat !== null}
          >
            {exportingFormat === "csv" ? "Exporting CSV..." : "Export CSV"}
          </button>
          <button
            type="button"
            className="btn"
            onClick={() => void handleExport("json")}
            disabled={exportingFormat !== null}
          >
            {exportingFormat === "json" ? "Exporting JSON..." : "Export JSON"}
          </button>
        </div>
      </div>

      <FilterBar
        label="Filter audit trail"
        resultCount={data ? data.total : undefined}
        hasActiveFilters={hasFilters}
        onReset={resetFilters}
      >
        <FilterField id="audit-search" label="Search">
          <input
            id="audit-search"
            type="search"
            className="input"
            placeholder="Actor, resource, action, summary..."
            value={filters.search}
            onChange={(event) => updateFilter("search", event.target.value)}
          />
        </FilterField>

        <FilterField id="audit-source" label="Source">
          <select
            id="audit-source"
            className="select"
            value={filters.source}
            onChange={(event) => updateFilter("source", event.target.value as AuditSource | "")}
          >
            <option value="">All sources</option>
            {AUDIT_SOURCES.map((source) => (
              <option key={source} value={source}>
                {auditSourceFilterLabel(source)}
              </option>
            ))}
          </select>
        </FilterField>

        <FilterField id="audit-outcome" label="Outcome">
          <select
            id="audit-outcome"
            className="select"
            value={filters.outcome}
            onChange={(event) => updateFilter("outcome", event.target.value as AuditOutcome | "")}
          >
            <option value="">All outcomes</option>
            {AUDIT_OUTCOMES.map((outcome) => (
              <option key={outcome} value={outcome}>
                {auditOutcomeLabel(outcome)}
              </option>
            ))}
          </select>
        </FilterField>

        <FilterField id="audit-kind" label="Resource kind">
          <select
            id="audit-kind"
            className="select"
            value={filters.resourceKind}
            onChange={(event) =>
              updateFilter("resourceKind", event.target.value as AuditResourceKind | "")
            }
          >
            <option value="">All resources</option>
            {AUDIT_RESOURCE_KINDS.map((kind) => (
              <option key={kind} value={kind}>
                {kind}
              </option>
            ))}
          </select>
        </FilterField>

        <Combobox
          strict
          label="Namespace"
          value={filters.namespace}
          options={namespaceOptions}
          onChange={(value) => updateFilter("namespace", value)}
        />

        <FilterField id="audit-range" label="Time range">
          <select
            id="audit-range"
            className="select"
            value={filters.range}
            onChange={(event) => updateFilter("range", event.target.value as AuditTimeRange)}
          >
            {AUDIT_TIME_RANGES.map((option) => (
              <option key={option.value} value={option.value}>
                {option.label}
              </option>
            ))}
          </select>
        </FilterField>
      </FilterBar>

      {error ? (
        <div className="banner banner--error" role="alert">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <div>
              <strong>
                {error.status === 401
                  ? "Session expired"
                  : errorContext === "export"
                    ? "Could not export audit trail."
                    : "Could not load audit trail."}
              </strong>
              <p style={{ margin: "0.25rem 0 0" }}>{error.message}</p>
            </div>
            {error.status === 401 ? (
              <SignInAgainButton />
            ) : errorContext === "export" ? (
              <button type="button" className="btn btn--sm" onClick={() => setError(null)}>
                Dismiss
              </button>
            ) : (
              <button type="button" className="btn btn--sm" onClick={handleRetry}>
                Retry
              </button>
            )}
          </div>
        </div>
      ) : null}

      {!data && !error ? (
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading audit trail...</p>
          <p className="state-box__message">
            Fetching retained Web Console and Kubernetes API audit entries.
          </p>
        </div>
      ) : null}

      {!loading && !error && data && data.total === 0 && !hasNarrowingFilters && filters.range === "all" ? (
        <div className="state-box">
          <p className="state-box__title">No audit entries recorded yet</p>
          <p className="state-box__message">
            Mutations from the Web Console and direct Kubernetes API writes will appear here.
          </p>
        </div>
      ) : null}

      {!loading && !error && data && data.total === 0 && !hasNarrowingFilters && filters.range !== "all" ? (
        <div className="state-box">
          <p className="state-box__title">
            No audit entries in the {activeRangeLabel.toLowerCase()}
          </p>
          <p className="state-box__message">
            No mutations were recorded during the active {activeRangeLabel.toLowerCase()} window.
            Older retained entries may still be available.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button
              type="button"
              className="btn"
              onClick={() => updateFilter("range", "all")}
            >
              Show all retained
            </button>
          </div>
        </div>
      ) : null}

      {!loading && !error && data && data.total === 0 && hasNarrowingFilters ? (
        <div className="state-box">
          <p className="state-box__title">No audit entries match the current filters</p>
          <p className="state-box__message">
            {filters.range !== "all"
              ? `No entries matched within the active ${activeRangeLabel.toLowerCase()} window. Try showing all retained entries or resetting active filters.`
              : "Try adjusting or resetting active filters to inspect retained records."}
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            {filters.range !== "all" ? (
              <button
                type="button"
                className="btn"
                onClick={() => updateFilter("range", "all")}
              >
                Show all retained
              </button>
            ) : null}
            <button type="button" className="btn" onClick={resetFilters}>
              Reset filters
            </button>
          </div>
        </div>
      ) : null}

      {data && items.length > 0 ? (
        <div className="stack">
          <div className="table-wrap">
            <table className="data-table audit-table">
              <thead>
                <tr>
                  <th className="audit-table__expand-col">
                    <span className="sr-only">Details</span>
                  </th>
                  <th>Time</th>
                  <th>Outcome</th>
                  <th>Source</th>
                  <th>Actor</th>
                  <th>Action</th>
                  <th>Resource</th>
                  <th>Summary</th>
                </tr>
              </thead>
              <tbody>
                {items.map((entry) => {
                  const isExpanded = Boolean(expandedIds[entry.id]);
                  const detailId = `audit-detail-${entry.id}`;
                  const outcomeTone = auditOutcomeTone(entry.outcome);
                  const resourceText = formatResourceTarget(entry);

                  return (
                    <Fragment key={entry.id}>
                      <tr
                        className={`audit-row${isExpanded ? " audit-row--expanded" : ""}`}
                        onClick={(event) => handleRowClick(event, entry.id)}
                      >
                        <td className="audit-table__expand-cell">
                          <button
                            type="button"
                            className="audit-expand-btn"
                            aria-expanded={isExpanded}
                            aria-controls={detailId}
                            aria-label={
                              isExpanded
                                ? `Collapse details for ${entry.action}`
                                : `Expand details for ${entry.action}`
                            }
                            onClick={() => toggleRow(entry.id)}
                          >
                            <svg
                              viewBox="0 0 16 16"
                              width="14"
                              height="14"
                              aria-hidden="true"
                              focusable="false"
                              className={`audit-expand-btn__icon${
                                isExpanded ? " audit-expand-btn__icon--open" : ""
                              }`}
                            >
                              <path
                                d="M6 3.5L10.5 8 6 12.5"
                                fill="none"
                                stroke="currentColor"
                                strokeWidth="1.6"
                                strokeLinecap="round"
                                strokeLinejoin="round"
                              />
                            </svg>
                          </button>
                        </td>

                        <td className="audit-table__time-cell">
                          <TimezoneTimestamp iso={entry.timestamp} planTimezone="UTC" />
                        </td>

                        <td>
                          <span className={`audit-outcome audit-outcome--${outcomeTone}`}>
                            <span className="audit-outcome__dot" aria-hidden="true" />
                            <span>{auditOutcomeLabel(entry.outcome)}</span>
                          </span>
                        </td>

                        <td>
                          <span className={`audit-source audit-source--${entry.source}`}>
                            {auditSourceLabel(entry.source)}
                          </span>
                        </td>

                        <td>
                          <div className="audit-actor">
                            <span className="audit-actor__name mono">{entry.actor}</span>
                            {entry.actorEmail ? (
                              <span className="audit-actor__email">{entry.actorEmail}</span>
                            ) : null}
                          </div>
                        </td>

                        <td>
                          <code className="audit-action">{entry.action}</code>
                        </td>

                        <td>
                          <AuditResourceCell entry={entry} />
                        </td>

                        <td>
                          <div className="audit-summary">
                            <div className="audit-summary__main">{entry.summary}</div>
                            {entry.reason ? (
                              <div className="audit-summary__reason">{entry.reason}</div>
                            ) : null}
                          </div>
                        </td>
                      </tr>

                      {isExpanded ? (
                        <tr id={detailId} className="audit-detail-row">
                          <td colSpan={8}>
                            <div className="audit-detail">
                              <dl className="audit-detail__grid">
                                <div className="audit-detail__item">
                                  <dt>Entry ID</dt>
                                  <dd className="mono">{entry.id}</dd>
                                </div>

                                <div className="audit-detail__item">
                                  <dt>Actor</dt>
                                  <dd className="mono">{entry.actor}</dd>
                                </div>

                                <div className="audit-detail__item">
                                  <dt>Email</dt>
                                  <dd>
                                    {entry.actorEmail ? (
                                      entry.actorEmail
                                    ) : (
                                      <span className="muted">None</span>
                                    )}
                                  </dd>
                                </div>

                                <div className="audit-detail__item">
                                  <dt>Groups</dt>
                                  <dd>
                                    {entry.actorGroups && entry.actorGroups.length > 0 ? (
                                      <ul className="audit-detail__chips">
                                        {entry.actorGroups.map((group) => (
                                          <li key={group} className="tag mono">
                                            {group}
                                          </li>
                                        ))}
                                      </ul>
                                    ) : (
                                      <span className="muted">None</span>
                                    )}
                                  </dd>
                                </div>

                                <div className="audit-detail__item">
                                  <dt>Source</dt>
                                  <dd>{auditSourceFilterLabel(entry.source)}</dd>
                                </div>

                                {entry.httpMethod || entry.httpPath ? (
                                  <div className="audit-detail__item">
                                    <dt>HTTP Request</dt>
                                    <dd className="mono">
                                      {[entry.httpMethod, entry.httpPath]
                                        .filter(Boolean)
                                        .join(" ")}
                                    </dd>
                                  </div>
                                ) : null}

                                <div className="audit-detail__item">
                                  <dt>Resource</dt>
                                  <dd>
                                    {resourceText ? (
                                      <span className="mono">{resourceText}</span>
                                    ) : (
                                      <span className="muted">Cluster-wide</span>
                                    )}
                                  </dd>
                                </div>

                                <div className="audit-detail__item audit-detail__item--wide">
                                  <dt>Summary</dt>
                                  <dd>{entry.summary}</dd>
                                </div>

                                {entry.reason ? (
                                  <div className="audit-detail__item audit-detail__item--wide">
                                    <dt>Reason</dt>
                                    <dd className="audit-detail__reason">{entry.reason}</dd>
                                  </div>
                                ) : null}
                              </dl>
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

          <PaginationBar
            page={page}
            pageSize={pageSize}
            total={data.total}
            loading={loading || refreshing}
            onPageChange={setPage}
            onPageSizeChange={(nextSize) => {
              setPageSize(nextSize);
              setPage(1);
            }}
          />
        </div>
      ) : null}
    </div>
  );
}
