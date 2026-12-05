"use client";

import { ConfirmDeleteDialog } from "@/components/confirm-delete-dialog";
import { describeExceptionDeletion } from "@/lib/views/delete-confirmation";
import Link from "next/link";
import { useCallback, useEffect, useMemo, useState } from "react";
import { FilterBar, FilterField } from "@/components/filter-bar";
import { useFleetEvents } from "@/components/fleet-events-context";
import { OwnershipBadge } from "@/components/ownership-badge";
import { useCurrentUser } from "@/components/plan-actions-menu";
import { StatusBadge } from "@/components/status-badge";
import { TimezoneTimestamp } from "@/components/timezone-timestamp";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type ExceptionState,
  type ExceptionType,
  type ParsedApiError,
  type ScheduleException,
} from "@/lib/api/types";
import {
  DEFAULT_EXCEPTION_FILTERS,
  HIGH_EXCEPTION_COUNT_THRESHOLD,
  analyzeExceptions,
  extractExceptionFacets,
  filterExceptions,
  getExceptionState,
  getExceptionTargetNamespace,
  hasActiveExceptionFilters,
  isStaleException,
  type ExceptionFilters,
  type ExceptionHighlightFilter,
} from "@/lib/views/exceptions";

const EXCEPTION_STATES: readonly ExceptionState[] = ["Active", "Pending", "Expired", "Detached"];
const EXCEPTION_TYPES: readonly ExceptionType[] = ["extend", "suspend", "replace"];

export default function ExceptionsOverviewPage() {
  const { revision } = useFleetEvents();
  const [items, setItems] = useState<ScheduleException[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const [filters, setFilters] = useState<ExceptionFilters>(DEFAULT_EXCEPTION_FILTERS);
  const [notice, setNotice] = useState<{ kind: "success" | "error"; message: string } | null>(null);
  const me = useCurrentUser();
  const canDelete = Boolean(
    me?.permissions.rules.some((r) => r.resource === "exceptions" && r.actions.includes("delete")),
  );

  const loadExceptions = useCallback(async (isBackground = false) => {
    if (isBackground) {
      setRefreshing(true);
    } else {
      setLoading(true);
    }

    try {
      const client = createBrowserApiClient();
      const result = await client.GET("/api/v1/exceptions");
      if (result.error || !result.data) {
        setError(parseApiError(result.error, result.response.status));
        return;
      }
      setItems(result.data.items);
      setLoaded(true);
      setError(null);
    } catch {
      setError({
        status: 0,
        code: "network_error",
        message: "Unable to load schedule exceptions. Check connectivity and retry.",
      });
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void loadExceptions(loaded);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [revision, loadExceptions]);

  const insights = useMemo(() => analyzeExceptions(items), [items]);
  const facets = useMemo(() => extractExceptionFacets(items), [items]);
  const filteredItems = useMemo(() => filterExceptions(items, filters), [items, filters]);
  const hasFilters = hasActiveExceptionFilters(filters);

  function updateFilter<K extends keyof ExceptionFilters>(key: K, value: ExceptionFilters[K]) {
    setFilters((prev) => ({ ...prev, [key]: value }));
  }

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
            onClick={() => void loadExceptions(true)}
            disabled={loading || refreshing}
          >
            {refreshing ? "Refreshing..." : "Refresh"}
          </button>
          <Link href="/exceptions/new" className="btn btn--primary">
            New Exception
          </Link>
        </div>
      </div>

      {loaded ? (
        <section className="summary-strip" aria-label="Exception summary">
          <div className="summary-metric">
            <div className="summary-metric__label">Total</div>
            <div className="summary-metric__value">{insights.total}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Active</div>
            <div className="summary-metric__value">{insights.active}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Pending</div>
            <div className="summary-metric__value">{insights.pending}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Expiring soon</div>
            <div className="summary-metric__value">{insights.expiringSoon.length}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Stale / expired</div>
            <div className="summary-metric__value">{insights.stale.length}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">
              Plans with {HIGH_EXCEPTION_COUNT_THRESHOLD}+ exceptions
            </div>
            <div className="summary-metric__value">{insights.highCountPlans.length}</div>
          </div>
        </section>
      ) : null}

      {insights.expiringSoon.length > 0 ||
      insights.stale.length > 0 ||
      insights.highCountPlans.length > 0 ? (
        <section className="stack" aria-label="Exception highlights">
          {insights.expiringSoon.length > 0 ? (
            <div className="banner banner--warning">
              <div className="row" style={{ justifyContent: "space-between" }}>
                <div>
                  <strong>
                    {insights.expiringSoon.length} exception
                    {insights.expiringSoon.length === 1 ? "" : "s"} expiring soon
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

          {insights.stale.length > 0 ? (
            <div className="banner banner--warning">
              <div className="row" style={{ justifyContent: "space-between" }}>
                <div>
                  <strong>
                    {insights.stale.length} stale or expired exception
                    {insights.stale.length === 1 ? "" : "s"} still present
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

          {insights.highCountPlans.length > 0 ? (
            <div className="banner banner--info">
              <strong>
                Plans with high exception counts ({HIGH_EXCEPTION_COUNT_THRESHOLD} or more)
              </strong>
              <p style={{ margin: "0.25rem 0 0.5rem" }}>
                Frequent exceptions can indicate a base plan schedule that should be updated directly.
              </p>
              <div className="row">
                {insights.highCountPlans.map((entry) => (
                  <Link
                    key={entry.planKey}
                    href={`/plans/${encodeURIComponent(entry.namespace)}/${encodeURIComponent(entry.planName)}`}
                    className="tag tag--warn"
                  >
                    {entry.planKey}: {entry.total} exceptions ({entry.activeCount} active)
                  </Link>
                ))}
              </div>
            </div>
          ) : null}
        </section>
      ) : null}

      <FilterBar
        label="Filter schedule exceptions"
        resultCount={filteredItems.length}
        totalCount={items.length}
        hasActiveFilters={hasFilters}
        onReset={() => setFilters(DEFAULT_EXCEPTION_FILTERS)}
      >
        <FilterField id="exc-search" label="Search">
          <input
            id="exc-search"
            type="search"
            className="input"
            placeholder="Exception, plan, message..."
            value={filters.search}
            onChange={(event) => updateFilter("search", event.target.value)}
          />
        </FilterField>

        <FilterField id="exc-namespace" label="Namespace">
          <select
            id="exc-namespace"
            className="select"
            value={filters.namespace}
            onChange={(event) => updateFilter("namespace", event.target.value)}
          >
            <option value="">All namespaces</option>
            {facets.namespaces.map((ns) => (
              <option key={ns} value={ns}>
                {ns}
              </option>
            ))}
          </select>
        </FilterField>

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
                {type}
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
              onClick={() => void loadExceptions(false)}
            >
              Retry
            </button>
          </div>
        </div>
      ) : null}

      {notice ? (
        <div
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

      {!loading && !error && loaded && items.length === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No ScheduleExceptions found</p>
          <p className="state-box__message">
            No schedule overrides are currently configured. Create an exception to temporarily suspend, extend, or
            replace a plan schedule.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <Link href="/exceptions/new" className="btn btn--primary">
              Create ScheduleException
            </Link>
          </div>
        </div>
      ) : null}

      {!loading && items.length > 0 && filteredItems.length === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No exceptions match the current filters</p>
          <p className="state-box__message">
            Clear your filters to inspect all {items.length} exceptions.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button
              type="button"
              className="btn"
              onClick={() => setFilters(DEFAULT_EXCEPTION_FILTERS)}
            >
              Clear filters
            </button>
          </div>
        </div>
      ) : null}

      {filteredItems.length > 0 ? (
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Exception</th>
                <th>Target Plan</th>
                <th>Type &amp; Windows</th>
                <th>State</th>
                <th>Validity Window</th>
                <th>Ownership</th>
                <th>Action</th>
              </tr>
            </thead>
            <tbody>
              {filteredItems.map((exc) => {
                const state = getExceptionState(exc);
                const stale = isStaleException(exc);
                const planNs = getExceptionTargetNamespace(exc);
                const planHref = `/plans/${encodeURIComponent(planNs)}/${encodeURIComponent(exc.spec.planRef.name)}`;
                const editHref = `/exceptions/${encodeURIComponent(exc.metadata.namespace)}/${encodeURIComponent(exc.metadata.name)}/edit`;

                return (
                  <tr key={`${exc.metadata.namespace}/${exc.metadata.name}`}>
                    <td>
                      <div className="stack" style={{ gap: "0.25rem" }}>
                        <div className="row">
                          <Link href={editHref} style={{ fontWeight: 600 }}>
                            {exc.metadata.name}
                          </Link>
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
                        <Link href={planHref} style={{ fontWeight: 600 }}>
                          {exc.spec.planRef.name}
                        </Link>
                        <span className="tag">{planNs}</span>
                      </div>
                    </td>

                    <td>
                      <div className="stack" style={{ gap: "0.25rem" }}>
                        <span className="tag">{exc.spec.type}</span>
                        <span className="muted" style={{ fontSize: "0.78rem" }}>
                          {exc.spec.windows.length} window{exc.spec.windows.length === 1 ? "" : "s"}
                          {exc.spec.leadTime ? `, lead ${exc.spec.leadTime}` : ""}
                        </span>
                      </div>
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
                              void loadExceptions(true);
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
      ) : null}
    </div>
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
