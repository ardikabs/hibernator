"use client";

import Link from "next/link";
import { useCallback, useEffect, useMemo, useState } from "react";
import { FilterBar, FilterField } from "@/components/filter-bar";
import { useFleetEvents } from "@/components/fleet-events-context";
import { OwnershipBadge } from "@/components/ownership-badge";
import { StatusBadge } from "@/components/status-badge";
import { TimezoneTimestamp } from "@/components/timezone-timestamp";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type ConnectorKind,
  type ConnectorSummary,
  type ParsedApiError,
} from "@/lib/api/types";
import {
  DEFAULT_CONNECTOR_FILTERS,
  connectorHref,
  connectorReadyBadge,
  connectorTypeLabel,
  connectorUsedByLabel,
  extractConnectorNamespaces,
  filterConnectors,
  hasActiveConnectorFilters,
  summarizeExecutorAccess,
  type ConnectorFilters,
  type ConnectorReadyFilter,
} from "@/lib/views/connectors";

export default function ConnectorsPage() {
  const { revision } = useFleetEvents();
  const [items, setItems] = useState<ConnectorSummary[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const [filters, setFilters] = useState<ConnectorFilters>(DEFAULT_CONNECTOR_FILTERS);

  const loadConnectors = useCallback(async (isBackground = false) => {
    if (isBackground) {
      setRefreshing(true);
    } else {
      setLoading(true);
    }
    try {
      const result = await createBrowserApiClient().GET("/api/v1/connectors");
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
        message: "Unable to load connectors. Check connectivity and retry.",
      });
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  // Connector probe results and plan changes both arrive on the fleet stream; any event can
  // change readiness or the "used by" counts, so each one refreshes the list.
  useEffect(() => {
    void loadConnectors(loaded);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [revision, loadConnectors]);

  const namespaces = useMemo(() => extractConnectorNamespaces(items), [items]);
  const filtered = useMemo(() => filterConnectors(items, filters), [items, filters]);
  const hasFilters = hasActiveConnectorFilters(filters);
  const readyCount = items.filter((c) => c.ready).length;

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
            onClick={() => void loadConnectors(true)}
            disabled={loading || refreshing}
          >
            {refreshing ? "Refreshing..." : "Refresh"}
          </button>
          <Link href="/connectors/new" className="btn btn--primary">
            New connector
          </Link>
        </div>
      </div>

      {loaded && items.length > 0 ? (
        <section className="summary-strip" aria-label="Connector summary">
          <div className="summary-metric">
            <div className="summary-metric__label">Total</div>
            <div className="summary-metric__value">{items.length}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Ready</div>
            <div className="summary-metric__value">{readyCount}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Not ready</div>
            <div className="summary-metric__value">{items.length - readyCount}</div>
          </div>
        </section>
      ) : null}

      <FilterBar
        label="Filter connectors"
        resultCount={filtered.length}
        totalCount={items.length}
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
        <FilterField id="conn-namespace" label="Namespace">
          <select
            id="conn-namespace"
            className="select"
            value={filters.namespace}
            onChange={(event) => updateFilter("namespace", event.target.value)}
          >
            <option value="">All namespaces</option>
            {namespaces.map((ns) => (
              <option key={ns} value={ns}>
                {ns}
              </option>
            ))}
          </select>
        </FilterField>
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
            <button type="button" className="btn btn--sm" onClick={() => void loadConnectors(false)}>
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

      {!loading && !error && loaded && items.length === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No connectors yet</p>
          <p className="state-box__message">
            A connector tells Hibernator how to reach an AWS account or a Kubernetes cluster. Create one before
            your first plan; only the noop executor works without one.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <Link href="/connectors/new" className="btn btn--primary">
              New connector
            </Link>
          </div>
        </div>
      ) : null}

      {!loading && items.length > 0 && filtered.length === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No connectors match the current filters</p>
          <p className="state-box__message">Clear your filters to see all {items.length} connectors.</p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button type="button" className="btn" onClick={() => setFilters(DEFAULT_CONNECTOR_FILTERS)}>
              Clear filters
            </button>
          </div>
        </div>
      ) : null}

      {filtered.length > 0 ? (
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
              {filtered.map((c) => {
                const badge = connectorReadyBadge(c);
                const access = summarizeExecutorAccess(c.executorAccess);
                const usedBy = c.usedByCount;
                return (
                  <tr key={`${c.kind}/${c.namespace}/${c.name}`}>
                    <td>
                      <div className="row">
                        <Link href={connectorHref(c.kind, c.namespace, c.name)} style={{ fontWeight: 600 }}>
                          {c.name}
                        </Link>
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
      ) : null}
    </div>
  );
}
