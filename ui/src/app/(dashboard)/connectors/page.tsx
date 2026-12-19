"use client";

import { AppLink } from "@/components/app-link";
import { useCallback, useMemo, useState } from "react";
import { Combobox } from "@/components/combobox";
import { FilterBar, FilterField } from "@/components/filter-bar";
import { useFleetEvents } from "@/components/fleet-events-context";
import { OwnershipBadge } from "@/components/ownership-badge";
import { PaginationBar } from "@/components/pagination-bar";
import { StatusBadge } from "@/components/status-badge";
import { TimezoneTimestamp } from "@/components/timezone-timestamp";
import { createBrowserApiClient } from "@/lib/api/client";
import { facetOptions } from "@/lib/forms/combobox";
import {
  parseApiError,
  type ConnectorFacets,
  type ConnectorKind,
  type ConnectorSummary,
  type ConnectorSummaryCounts,
} from "@/lib/api/types";
import { useDebouncedValue } from "@/lib/hooks/latest-request";
import {
  useChunkedPagination,
  useFilteredFleetRevision,
  type ChunkFetcher,
} from "@/lib/hooks/use-chunked-pagination";
import {
  DEFAULT_CONNECTOR_FILTERS,
  connectorHref,
  connectorReadyBadge,
  connectorTypeLabel,
  connectorUsedByLabel,
  hasActiveConnectorFilters,
  summarizeExecutorAccess,
  type ConnectorFilters,
  type ConnectorReadyFilter,
} from "@/lib/views/connectors";

interface ConnectorListMeta {
  summary: ConnectorSummaryCounts;
  facets: ConnectorFacets;
}

const EMPTY_CONNECTOR_FACETS: ConnectorFacets = {
  namespaces: [],
};

const CONNECTOR_EVENT_PREFIXES = ["connector.", "plan."] as const;

export default function ConnectorsPage() {
  const { revision, lastEvent } = useFleetEvents();
  const [filters, setFilters] = useState<ConnectorFilters>(DEFAULT_CONNECTOR_FILTERS);
  const debouncedSearch = useDebouncedValue(filters.search.trim(), 300);

  // Connector probe results and plan changes both arrive on the fleet stream; either can
  // change readiness or the "used by" counts.
  const refreshRevision = useFilteredFleetRevision(revision, lastEvent, CONNECTOR_EVENT_PREFIXES);

  const filterKey = useMemo(
    () =>
      JSON.stringify({
        search: debouncedSearch,
        namespace: filters.namespace,
        kind: filters.kind,
        ready: filters.ready,
      }),
    [debouncedSearch, filters.namespace, filters.kind, filters.ready],
  );

  const fetchChunk = useCallback<ChunkFetcher<ConnectorSummary, ConnectorListMeta>>(
    async ({ limit, offset, signal }) => {
      const query: {
        namespace?: string;
        kind?: ConnectorKind;
        ready?: boolean;
        search?: string;
        limit: number;
        offset: number;
      } = { limit, offset };

      if (filters.namespace) {
        query.namespace = filters.namespace;
      }
      if (filters.kind) {
        query.kind = filters.kind;
      }
      if (filters.ready === "ready") {
        query.ready = true;
      } else if (filters.ready === "notReady") {
        query.ready = false;
      }
      if (debouncedSearch) {
        query.search = debouncedSearch;
      }

      const result = await createBrowserApiClient().GET("/api/v1/connectors", {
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
    [debouncedSearch, filters.namespace, filters.kind, filters.ready],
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
  } = useChunkedPagination<ConnectorSummary, ConnectorListMeta>({
    filterKey,
    fetchChunk,
    refreshRevision,
    networkErrorMessage: "Unable to load connectors. Check connectivity and retry.",
  });

  const summary = meta?.summary;
  const facets = meta?.facets ?? EMPTY_CONNECTOR_FACETS;
  const namespaceOptions = useMemo(
    () => facetOptions(facets.namespaces, "All namespaces"),
    [facets.namespaces],
  );
  const hasFilters = hasActiveConnectorFilters(filters);

  function updateFilter<K extends keyof ConnectorFilters>(key: K, value: ConnectorFilters[K]) {
    setFilters((prev) => ({ ...prev, [key]: value }));
  }

  return (
    <div className="stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">Connectors</h1>
          <p className="page-subtitle">
            How Hibernator reaches your clouds and clusters. Every executor except noop needs one.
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
          <AppLink href="/connectors/new" className="btn btn--primary">
            New connector
          </AppLink>
        </div>
      </div>

      {loaded && summary && summary.total > 0 ? (
        <section className="summary-strip" aria-label="Connector summary">
          <div className="summary-metric">
            <div className="summary-metric__label">Total</div>
            <div className="summary-metric__value">{summary.total}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Ready</div>
            <div className="summary-metric__value">{summary.ready}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Not ready</div>
            <div className="summary-metric__value">{summary.notReady}</div>
          </div>
        </section>
      ) : null}

      <FilterBar
        label="Filter connectors"
        resultCount={loaded ? pagination.total : undefined}
        totalCount={loaded && summary ? summary.total : undefined}
        hasActiveFilters={hasFilters}
        onReset={() => setFilters(DEFAULT_CONNECTOR_FILTERS)}
      >
        <FilterField id="conn-search" label="Search">
          <input
            id="conn-search"
            type="search"
            className="input"
            placeholder="Name, type, probe message..."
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
        <FilterField id="conn-kind" label="Kind">
          <select
            id="conn-kind"
            className="select"
            value={filters.kind}
            onChange={(event) => updateFilter("kind", event.target.value as ConnectorKind | "")}
          >
            <option value="">All kinds</option>
            <option value="CloudProvider">CloudProvider</option>
            <option value="K8SCluster">K8SCluster</option>
          </select>
        </FilterField>
        <FilterField id="conn-ready" label="Readiness">
          <select
            id="conn-ready"
            className="select"
            value={filters.ready}
            onChange={(event) => updateFilter("ready", event.target.value as ConnectorReadyFilter)}
          >
            <option value="">Any</option>
            <option value="ready">Ready</option>
            <option value="notReady">Not ready</option>
          </select>
        </FilterField>
      </FilterBar>

      {error ? (
        <div className="banner banner--error" role="alert">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <div>
              <strong>{error.status === 403 ? "Access denied" : "Failed to load connectors"}</strong>
              <p style={{ margin: "0.25rem 0 0" }}>{error.message}</p>
            </div>
            <button type="button" className="btn btn--sm" onClick={refresh}>
              Retry
            </button>
          </div>
        </div>
      ) : null}

      {loading && !loaded ? (
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading connectors</p>
          <p className="state-box__message">Fetching CloudProviders and K8SClusters with their probe results.</p>
        </div>
      ) : null}

      {!loading && !error && loaded && (summary?.total ?? 0) === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No connectors yet</p>
          <p className="state-box__message">
            A connector tells Hibernator how to reach an AWS account or a Kubernetes cluster. Create one before
            your first plan; only the noop executor works without one.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <AppLink href="/connectors/new" className="btn btn--primary">
              New connector
            </AppLink>
          </div>
        </div>
      ) : null}

      {!loading && !loadingChunk && !error && loaded && (summary?.total ?? 0) > 0 && pagination.total === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No connectors match the current filters</p>
          <p className="state-box__message">
            Clear your filters to see all {summary?.total ?? 0} connectors.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button type="button" className="btn" onClick={() => setFilters(DEFAULT_CONNECTOR_FILTERS)}>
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
                  <th>Connector</th>
                  <th>Kind &amp; type</th>
                  <th>Probe</th>
                  <th>Last probe</th>
                  <th>Executor access</th>
                  <th>Used by</th>
                  <th>Ownership</th>
                </tr>
              </thead>
              <tbody>
                {items.map((c) => {
                const badge = connectorReadyBadge(c);
                const access = summarizeExecutorAccess(c.executorAccess);
                const usedBy = c.usedByCount;
                return (
                  <tr key={`${c.kind}/${c.namespace}/${c.name}`}>
                    <td>
                      <div className="row">
                        <AppLink href={connectorHref(c.kind, c.namespace, c.name)} style={{ fontWeight: 600 }}>
                          {c.name}
                        </AppLink>
                        <span className="tag">{c.namespace}</span>
                      </div>
                    </td>
                    <td>
                      <div className="stack" style={{ gap: "0.2rem" }}>
                        <span>{c.kind}</span>
                        <span className="muted" style={{ fontSize: "0.78rem" }}>
                          {connectorTypeLabel(c)}
                        </span>
                      </div>
                    </td>
                    <td>
                      <div className="stack" style={{ gap: "0.25rem" }}>
                        <StatusBadge status={badge.status} label={badge.label} compact />
                        {c.message ? (
                          <span className="muted connector-message" style={{ fontSize: "0.78rem" }}>
                            {c.message}
                          </span>
                        ) : null}
                      </div>
                    </td>
                    <td style={{ fontSize: "0.82rem" }}>
                      {c.lastProbeTime ? (
                        <TimezoneTimestamp iso={c.lastProbeTime} planTimezone="UTC" inline />
                      ) : (
                        <span className="muted">Never</span>
                      )}
                    </td>
                    <td>
                      <span
                        className={access.total > 0 && access.allowed < access.total ? "tag tag--warn" : "tag"}
                        title={(c.executorAccess ?? [])
                          .map((a) => `${a.type}: ${a.allowed ? "allowed" : `denied${a.reason ? ` (${a.reason})` : ""}`}`)
                          .join("\n")}
                      >
                        {access.label}
                      </span>
                    </td>
                    <td className="tabular-nums">
                      {usedBy === undefined || usedBy === 0 ? (
                        <span className="muted">{connectorUsedByLabel(usedBy)}</span>
                      ) : (
                        connectorUsedByLabel(usedBy)
                      )}
                    </td>
                    <td>{c.ownership ? <OwnershipBadge ownership={c.ownership} /> : null}</td>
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
