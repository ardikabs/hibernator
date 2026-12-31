"use client";

import { ConfirmDeleteDialog } from "@/components/confirm-delete-dialog";
import {
  describeExceptionDeletion,
  formatDeleteErrorNotice,
  shouldSurfaceDeleteErrorOnPage,
} from "@/lib/views/delete-confirmation";
import { AppLink } from "@/components/app-link";
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "next/navigation";
import { Combobox } from "@/components/combobox";
import { FilterBar, FilterField } from "@/components/filter-bar";
import { useFleetEvents } from "@/components/fleet-events-context";
import { OwnershipBadge } from "@/components/ownership-badge";
import { PaginationBar } from "@/components/pagination-bar";
import { useCurrentUser } from "@/components/plan-actions-menu";
import { StatusBadge } from "@/components/status-badge";
import { TimezoneTimestamp } from "@/components/timezone-timestamp";
import { useAppRouter } from "@/components/use-app-router";
import { createBrowserApiClient } from "@/lib/api/client";
import { facetOptions } from "@/lib/forms/combobox";
import {
  parseApiError,
  type ExceptionFacets,
  type ExceptionState,
  type ExceptionSummary,
  type ExceptionType,
  type ParsedApiError,
  type ScheduleException,
} from "@/lib/api/types";
import { useDebouncedValue } from "@/lib/hooks/latest-request";
import {
  useChunkedPagination,
  useFilteredFleetRevision,
  type ChunkFetcher,
} from "@/lib/hooks/use-chunked-pagination";
import {
  DEFAULT_EXCEPTION_FILTERS,
  HIGH_EXCEPTION_COUNT_THRESHOLD,
  getExceptionReason,
  getExceptionReference,
  getExceptionState,
  getExceptionTargetNamespace,
  hasActiveExceptionFilters,
  isSafeHttpUrl,
  isStaleException,
  type ExceptionFilters,
  type ExceptionHighlightFilter,
} from "@/lib/views/exceptions";

const EXCEPTION_STATES: readonly ExceptionState[] = ["Active", "Pending", "Expired", "Detached"];
const EXCEPTION_TYPES: readonly ExceptionType[] = ["awake", "replace", "suspend"];
const EXCEPTION_EVENT_PREFIXES = ["exception."] as const;

interface ExceptionListMeta {
  summary: ExceptionSummary;
  facets: ExceptionFacets;
}

const EMPTY_EXCEPTION_FACETS: ExceptionFacets = {
  namespaces: [],
};

function ExceptionsOverviewContent() {
  const router = useAppRouter();
  const searchParams = useSearchParams();
  const urlNamespace = searchParams.get("namespace") ?? "";
  const urlSearch = searchParams.get("search") ?? "";

  const { revision, lastEvent } = useFleetEvents();
  const [filters, setFilters] = useState<ExceptionFilters>(() => ({
    ...DEFAULT_EXCEPTION_FILTERS,
    namespace: urlNamespace,
    search: urlSearch,
  }));
  const [notice, setNotice] = useState<{ kind: "success" | "error"; message: string } | null>(null);
  const noticeRef = useRef<HTMLDivElement>(null);
  const prevUrlRef = useRef({ namespace: urlNamespace, search: urlSearch });

  useEffect(() => {
    const prevUrl = prevUrlRef.current;
    if (prevUrl.namespace === urlNamespace && prevUrl.search === urlSearch) {
      return;
    }
    prevUrlRef.current = { namespace: urlNamespace, search: urlSearch };

    if (urlNamespace || urlSearch) {
      setFilters({
        ...DEFAULT_EXCEPTION_FILTERS,
        namespace: urlNamespace,
        search: urlSearch,
      });
    } else {
      setFilters((prev) => ({
        ...prev,
        namespace: prev.namespace === prevUrl.namespace ? "" : prev.namespace,
        search: prev.search === prevUrl.search ? "" : prev.search,
      }));
    }
  }, [urlNamespace, urlSearch]);

  useEffect(() => {
    if (notice?.kind === "error") {
      noticeRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  }, [notice]);
  const me = useCurrentUser();
  const canDelete = Boolean(
    me?.permissions.rules.some((r) => r.resource === "exceptions" && r.actions.includes("delete")),
  );

  const debouncedSearch = useDebouncedValue(filters.search.trim(), 300);
  const refreshRevision = useFilteredFleetRevision(revision, lastEvent, EXCEPTION_EVENT_PREFIXES);

  const filterKey = useMemo(
    () =>
      JSON.stringify({
        search: debouncedSearch,
        namespace: filters.namespace,
        state: filters.state,
        type: filters.type,
        highlight: filters.highlight,
      }),
    [debouncedSearch, filters.namespace, filters.state, filters.type, filters.highlight],
  );

  const fetchChunk = useCallback<ChunkFetcher<ScheduleException, ExceptionListMeta>>(
    async ({ limit, offset, signal }) => {
      const query: {
        namespace?: string;
        state?: ExceptionState;
        type?: ExceptionType;
        expiringSoon?: boolean;
        stale?: boolean;
        search?: string;
        limit: number;
        offset: number;
      } = { limit, offset };

      if (filters.namespace) {
        query.namespace = filters.namespace;
      }
      if (filters.state) {
        query.state = filters.state;
      }
      if (filters.type) {
        query.type = filters.type;
      }
      if (filters.highlight === "expiringSoon") {
        query.expiringSoon = true;
      } else if (filters.highlight === "stale") {
        query.stale = true;
      }
      if (debouncedSearch) {
        query.search = debouncedSearch;
      }

      const client = createBrowserApiClient();
      const result = await client.GET("/api/v1/exceptions", {
        params: { query },
        signal,
      });
      if (result.error || !result.data) {
        return {
          ok: false,
          error: parseApiError(result.error, result.response.status),
        };
      }
      return {
        ok: true,
        items: result.data.items,
        pagination: result.data.pagination,
        meta: {
          summary: result.data.summary,
          facets: result.data.facets,
        },
      };
    },
    [debouncedSearch, filters.namespace, filters.state, filters.type, filters.highlight],
  );

  const {
    items,
    meta,
    pagination,
    page,
    pageSize,
    loaded,
    loading,
    loadingChunk,
    refreshing,
    error,
    setPage,
    setPageSize,
    refresh,
  } = useChunkedPagination<ScheduleException, ExceptionListMeta>({
    filterKey,
    fetchChunk,
    refreshRevision,
    networkErrorMessage: "Unable to load schedule exceptions. Check connectivity and retry.",
  });

  const summary = meta?.summary;
  const facets = meta?.facets ?? EMPTY_EXCEPTION_FACETS;
  const namespaceOptions = useMemo(
    () => facetOptions(facets.namespaces, "All namespaces"),
    [facets.namespaces],
  );
  const hasFilters = hasActiveExceptionFilters(filters);

  function updateFilter<K extends keyof ExceptionFilters>(key: K, value: ExceptionFilters[K]) {
    setFilters((prev) => ({ ...prev, [key]: value }));
  }

  const resetFilters = useCallback(() => {
    setFilters(DEFAULT_EXCEPTION_FILTERS);
    if (searchParams.toString() !== "") {
      router.replace("/exceptions", { scroll: false });
    }
  }, [router, searchParams]);

  return (
    <div className="stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">Schedule Exceptions</h1>
          <p className="page-subtitle">
            Monitor active overrides, expiring windows, stale exceptions, and plans accumulating frequent exceptions.
          </p>
        </div>

        <div className="actions">
          <button
            type="button"
            className="btn"
            onClick={refresh}
            disabled={loading || refreshing}
          >
            {refreshing ? "Refreshing..." : "Refresh"}
          </button>
          <AppLink href="/exceptions/new" className="btn btn--primary">
            New Exception
          </AppLink>
        </div>
      </div>

      {loaded && summary ? (
        <section className="summary-strip" aria-label="Exception summary">
          <div className="summary-metric">
            <div className="summary-metric__label">Total</div>
            <div className="summary-metric__value">{summary.total}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Active</div>
            <div className="summary-metric__value">{summary.active}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Pending</div>
            <div className="summary-metric__value">{summary.pending}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Expiring soon</div>
            <div className="summary-metric__value">{summary.expiringSoon}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Stale / expired</div>
            <div className="summary-metric__value">{summary.stale}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">
              Plans with {HIGH_EXCEPTION_COUNT_THRESHOLD}+ exceptions
            </div>
            <div className="summary-metric__value">{summary.highCountPlans.length}</div>
          </div>
        </section>
      ) : null}

      {summary &&
      (summary.expiringSoon > 0 || summary.stale > 0 || summary.highCountPlans.length > 0) ? (
        <section className="stack" aria-label="Exception highlights">
          {summary.expiringSoon > 0 ? (
            <div className="banner banner--warning">
              <div className="row" style={{ justifyContent: "space-between" }}>
                <div>
                  <strong>
                    {summary.expiringSoon} exception
                    {summary.expiringSoon === 1 ? "" : "s"} expiring soon
                  </strong>
                  <span style={{ marginLeft: "0.5rem" }}>
                    Review validity windows if an override needs to be extended.
                  </span>
                </div>
                <button
                  type="button"
                  className={`btn btn--sm${filters.highlight === "expiringSoon" ? " btn--active" : ""}`}
                  onClick={() =>
                    updateFilter(
                      "highlight",
                      filters.highlight === "expiringSoon" ? "all" : "expiringSoon",
                    )
                  }
                >
                  {filters.highlight === "expiringSoon" ? "Show all" : "Filter expiring soon"}
                </button>
              </div>
            </div>
          ) : null}

          {summary.stale > 0 ? (
            <div className="banner banner--warning">
              <div className="row" style={{ justifyContent: "space-between" }}>
                <div>
                  <strong>
                    {summary.stale} stale or expired exception
                    {summary.stale === 1 ? "" : "s"} still present
                  </strong>
                  <span style={{ marginLeft: "0.5rem" }}>
                    Clean up expired exceptions to keep cluster schedules tidy.
                  </span>
                </div>
                <button
                  type="button"
                  className={`btn btn--sm${filters.highlight === "stale" ? " btn--active" : ""}`}
                  onClick={() =>
                    updateFilter("highlight", filters.highlight === "stale" ? "all" : "stale")
                  }
                >
                  {filters.highlight === "stale" ? "Show all" : "Filter stale"}
                </button>
              </div>
            </div>
          ) : null}

          {summary.highCountPlans.length > 0 ? (
            <div className="banner banner--info">
              <strong>
                Plans with high exception counts ({HIGH_EXCEPTION_COUNT_THRESHOLD} or more)
              </strong>
              <p style={{ margin: "0.25rem 0 0.5rem" }}>
                Frequent exceptions can indicate a base plan schedule that should be updated directly.
              </p>
              <div className="row">
                {summary.highCountPlans.map((entry) => {
                  const planKey = `${entry.namespace}/${entry.planName}`;
                  return (
                    <AppLink
                      key={planKey}
                      href={`/plans/${encodeURIComponent(entry.namespace)}/${encodeURIComponent(entry.planName)}`}
                      className="tag tag--warn"
                    >
                      {planKey}: {entry.total} exceptions ({entry.activeCount} active)
                    </AppLink>
                  );
                })}
              </div>
            </div>
          ) : null}
        </section>
      ) : null}

      <FilterBar
        label="Filter schedule exceptions"
        resultCount={loaded ? pagination.total : undefined}
        totalCount={loaded && summary ? summary.total : undefined}
        hasActiveFilters={hasFilters}
        onReset={resetFilters}
      >
        <FilterField id="exc-search" label="Search">
          <input
            id="exc-search"
            type="search"
            className="input"
            placeholder="Exception, plan, reason, reference..."
            value={filters.search}
            onChange={(event) => updateFilter("search", event.target.value)}
          />
        </FilterField>

        <Combobox
          strict
          label="Namespace"
          value={filters.namespace}
          options={namespaceOptions}
          onChange={(value) => updateFilter("namespace", value)}
        />

        <FilterField id="exc-state" label="State">
          <select
            id="exc-state"
            className="select"
            value={filters.state}
            onChange={(event) => updateFilter("state", event.target.value as ExceptionState | "")}
          >
            <option value="">All states</option>
            {EXCEPTION_STATES.map((state) => (
              <option key={state} value={state}>
                {state}
              </option>
            ))}
          </select>
        </FilterField>

        <FilterField id="exc-type" label="Type">
          <select
            id="exc-type"
            className="select"
            value={filters.type}
            onChange={(event) => updateFilter("type", event.target.value as ExceptionType | "")}
          >
            <option value="">All types</option>
            {EXCEPTION_TYPES.map((type) => (
              <option key={type} value={type}>
                {type === "suspend" ? "suspend (deprecated)" : type}
              </option>
            ))}
          </select>
        </FilterField>

        <FilterField id="exc-highlight" label="Attention">
          <select
            id="exc-highlight"
            className="select"
            value={filters.highlight}
            onChange={(event) =>
              updateFilter("highlight", event.target.value as ExceptionHighlightFilter)
            }
          >
            <option value="all">All exceptions</option>
            <option value="expiringSoon">Expiring soon</option>
            <option value="stale">Stale / expired</option>
          </select>
        </FilterField>
      </FilterBar>

      {error ? (
        <div className="banner banner--error" role="alert">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <div>
              <strong>
                {error.status === 403 ? "Access denied" : "Failed to load exceptions"}
              </strong>
              <p style={{ margin: "0.25rem 0 0" }}>{error.message}</p>
            </div>
            <button
              type="button"
              className="btn btn--sm"
              onClick={refresh}
            >
              Retry
            </button>
          </div>
        </div>
      ) : null}

      {notice ? (
        <div
          ref={noticeRef}
          className={`banner ${notice.kind === "success" ? "banner--success" : "banner--error"}`}
          role={notice.kind === "success" ? "status" : "alert"}
        >
          <div className="row" style={{ justifyContent: "space-between" }}>
            <span>{notice.message}</span>
            <button type="button" className="btn btn--sm" onClick={() => setNotice(null)}>
              Dismiss
            </button>
          </div>
        </div>
      ) : null}

      {loading && !loaded ? (
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading schedule exceptions</p>
          <p className="state-box__message">
            Fetching active, pending, and historical ScheduleException resources.
          </p>
        </div>
      ) : null}

      {!loading && !error && loaded && (summary?.total ?? 0) === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No ScheduleExceptions found</p>
          <p className="state-box__message">
            No schedule overrides are currently configured. Create an exception to temporarily keep
            awake or replace a plan schedule.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <AppLink href="/exceptions/new" className="btn btn--primary">
              Create ScheduleException
            </AppLink>
          </div>
        </div>
      ) : null}

      {!loading && !loadingChunk && !error && loaded && (summary?.total ?? 0) > 0 && pagination.total === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No exceptions match the current filters</p>
          <p className="state-box__message">
            Clear your filters to inspect all {summary?.total ?? 0} exceptions.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button
              type="button"
              className="btn"
              onClick={resetFilters}
            >
              Clear filters
            </button>
          </div>
        </div>
      ) : null}

      {items.length > 0 ? (
        <div className="stack">
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Exception</th>
                  <th>Target Plan</th>
                  <th>Type &amp; Windows</th>
                  <th>Reason</th>
                  <th>Source / Reference</th>
                  <th>State</th>
                  <th>Validity Window</th>
                  <th>Ownership</th>
                  <th>Action</th>
                </tr>
              </thead>
              <tbody>
                {items.map((exc) => {
                const state = getExceptionState(exc);
                const stale = isStaleException(exc);
                const planNs = getExceptionTargetNamespace(exc);
                const reason = getExceptionReason(exc);
                const reference = getExceptionReference(exc);
                const planHref = `/plans/${encodeURIComponent(planNs)}/${encodeURIComponent(exc.spec.planRef.name)}`;
                const editHref = `/exceptions/${encodeURIComponent(exc.metadata.namespace)}/${encodeURIComponent(exc.metadata.name)}/edit`;

                return (
                  <tr key={`${exc.metadata.namespace}/${exc.metadata.name}`}>
                    <td>
                      <div className="stack" style={{ gap: "0.25rem" }}>
                        <div className="row">
                          <AppLink href={editHref} style={{ fontWeight: 600 }}>
                            {exc.metadata.name}
                          </AppLink>
                          <span className="tag">{exc.metadata.namespace}</span>
                        </div>
                        <div className="row">
                          {exc.expiringSoon ? (
                            <span className="tag tag--warn">Expiring soon</span>
                          ) : null}
                          {stale ? <span className="tag tag--error">Stale / expired</span> : null}
                        </div>
                      </div>
                    </td>

                    <td>
                      <div className="row">
                        <AppLink href={planHref} style={{ fontWeight: 600 }}>
                          {exc.spec.planRef.name}
                        </AppLink>
                        <span className="tag">{planNs}</span>
                      </div>
                    </td>

                    <td>
                      <div className="stack" style={{ gap: "0.25rem" }}>
                        <div className="row" style={{ gap: "0.3rem" }}>
                          <span className="tag">{exc.spec.type}</span>
                          {exc.spec.type === "suspend" ? (
                            <span className="tag tag--warn">deprecated</span>
                          ) : null}
                        </div>
                        <span className="muted" style={{ fontSize: "0.78rem" }}>
                          {exc.spec.windows.length} window{exc.spec.windows.length === 1 ? "" : "s"}
                          {exc.spec.leadTime ? `, lead ${exc.spec.leadTime}` : ""}
                        </span>
                      </div>
                    </td>

                    <td>
                      {reason ? (
                        <span className="exception-cell-text" title={reason}>
                          {reason}
                        </span>
                      ) : (
                        <span className="muted">—</span>
                      )}
                    </td>

                    <td>
                      {reference ? (
                        isSafeHttpUrl(reference) ? (
                          <a
                            href={reference}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="exception-cell-link"
                            title={reference}
                          >
                            {reference}
                          </a>
                        ) : (
                          <span className="exception-cell-text" title={reference}>
                            {reference}
                          </span>
                        )
                      ) : (
                        <span className="muted">—</span>
                      )}
                    </td>

                    <td>
                      <div className="stack" style={{ gap: "0.25rem" }}>
                        <StatusBadge status={state} compact />
                        {exc.status.message ? (
                          <span className="muted" style={{ fontSize: "0.78rem" }}>
                            {exc.status.message}
                          </span>
                        ) : null}
                      </div>
                    </td>

                    <td>
                      <div className="stack" style={{ gap: "0.25rem", fontSize: "0.82rem" }}>
                        <div>
                          <span className="muted">From: </span>
                          <TimezoneTimestamp iso={exc.spec.validFrom} planTimezone="UTC" inline />
                        </div>
                        <div>
                          <span className="muted">Until: </span>
                          <TimezoneTimestamp iso={exc.spec.validUntil} planTimezone="UTC" inline />
                        </div>
                      </div>
                    </td>

                    <td>
                      <OwnershipBadge ownership={exc.ownership} showReference />
                    </td>

                    <td>
                      {canDelete ? (
                        <DeleteExceptionButton
                          exception={exc}
                          onDone={(result) => {
                            setNotice(result);
                            if (result.kind === "success") {
                              refresh();
                            }
                          }}
                        />
                      ) : (
                        <span className="muted">None</span>
                      )}
                    </td>
                  </tr>
                );
                })}
              </tbody>
            </table>
          </div>

          <PaginationBar
            page={page}
            pageSize={pageSize}
            total={pagination.total}
            unfilteredTotal={summary?.total}
            loading={loadingChunk}
            onPageChange={setPage}
            onPageSizeChange={setPageSize}
          />
        </div>
      ) : null}
    </div>
  );
}

export default function ExceptionsOverviewPage() {
  // useSearchParams needs a Suspense boundary for static rendering.
  return (
    <Suspense
      fallback={
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading schedule exceptions</p>
          <p className="state-box__message">
            Fetching active, pending, and historical ScheduleException resources.
          </p>
        </div>
      }
    >
      <ExceptionsOverviewContent />
    </Suspense>
  );
}

/** Delete for one exception: the button opens a dialog that asks for the exception's name. */
function DeleteExceptionButton({
  exception,
  onDone,
}: {
  exception: ScheduleException;
  onDone: (result: { kind: "success" | "error"; message: string }) => void;
}) {
  const [confirming, setConfirming] = useState(false);
  const { namespace, name } = exception.metadata;
  const editable = exception.ownership.editable;

  async function remove(): Promise<ParsedApiError | null> {
    try {
      const { error, response } = await createBrowserApiClient().DELETE("/api/v1/exceptions/{namespace}/{name}", {
        params: { path: { namespace, name } },
      });
      return error || !response.ok ? parseApiError(error, response.status) : null;
    } catch {
      return { status: 500, code: "network_error", message: "Couldn't reach the server to delete the exception." };
    }
  }

  return (
    <>
      <button
        type="button"
        className="btn btn--sm"
        disabled={!editable}
        title={editable ? `Delete ${name}` : exception.ownership.reason}
        onClick={() => setConfirming(true)}
      >
        Delete<span className="sr-only"> {name}</span>
      </button>
      {confirming ? (
        <ConfirmDeleteDialog
          noun="exception"
          namespace={namespace}
          name={name}
          consequences={describeExceptionDeletion(exception)}
          onConfirm={remove}
          onError={(err) => {
            if (shouldSurfaceDeleteErrorOnPage(err)) {
              setConfirming(false);
              onDone({
                kind: "error",
                message: formatDeleteErrorNotice(err),
              });
              return true;
            }
            return false;
          }}
          onCancel={() => setConfirming(false)}
          onDeleted={() => {
            setConfirming(false);
            onDone({ kind: "success", message: `Exception ${namespace}/${name} deleted.` });
          }}
        />
      ) : null}
    </>
  );
}
