"use client";

import Link from "next/link";
import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import { FilterBar, FilterField } from "@/components/filter-bar";
import { FleetSetupState, type FleetSetupStep } from "@/components/fleet-setup-state";
import { useFleetEvents } from "@/components/fleet-events-context";
import { OwnershipBadge } from "@/components/ownership-badge";
import { PlanActionsMenu } from "@/components/plan-actions-menu";
import { SignInAgainButton } from "@/components/sign-out-button";
import { StatusBadge } from "@/components/status-badge";
import { TimezoneTimestamp, formatRelativeCountdown } from "@/components/timezone-timestamp";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type ParsedApiError,
  type PlanPhase,
  type StatusBoardItem,
  type StatusBoardResponse,
} from "@/lib/api/types";
import {
  DEFAULT_STATUS_BOARD_FILTERS,
  extractStatusBoardFacets,
  filterStatusBoardItems,
  getEnvLabel,
  getTeamLabel,
  groupStatusBoardItems,
  hasActiveStatusBoardFilters,
  type StatusBoardFilters,
  type StatusBoardGroupBy,
} from "@/lib/views/status-board";
import { statusBoardSetupStep } from "@/lib/views/connectors";
import { planActionContextFromBoardItem } from "@/lib/views/plan-actions";

export default function StatusBoardPage() {
  const { revision } = useFleetEvents();
  const [data, setData] = useState<StatusBoardResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const [filters, setFilters] = useState<StatusBoardFilters>(DEFAULT_STATUS_BOARD_FILTERS);
  const [groupBy, setGroupBy] = useState<StatusBoardGroupBy>("none");
  const [expandedRows, setExpandedRows] = useState<Record<string, boolean>>({});
  // The last plan action's outcome; the row itself refreshes when the fleet event arrives.
  const [actionNotice, setActionNotice] = useState<string>("");

  const loadBoard = useCallback(async (isBackground = false) => {
    if (isBackground) {
      setRefreshing(true);
    } else {
      setLoading(true);
    }

    try {
      const client = createBrowserApiClient();
      const result = await client.GET("/api/v1/status-board");
      if (result.error || !result.data) {
        setError(parseApiError(result.error, result.response.status));
        return;
      }
      setData(result.data);
      setError(null);
    } catch {
      setError({
        status: 0,
        code: "network_error",
        message: "Unable to reach the Hibernator API. Check your network connection and retry.",
      });
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void loadBoard(data !== null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [revision, loadBoard]);

  const items = useMemo(() => data?.items ?? [], [data]);
  const facets = useMemo(() => extractStatusBoardFacets(items), [items]);
  const filteredItems = useMemo(() => filterStatusBoardItems(items, filters), [items, filters]);
  const groups = useMemo(
    () => groupStatusBoardItems(filteredItems, groupBy),
    [filteredItems, groupBy],
  );
  const activeFilterCount = hasActiveStatusBoardFilters(filters);

  function toggleRow(key: string) {
    setExpandedRows((prev) => ({ ...prev, [key]: !prev[key] }));
  }

  function updateFilter<K extends keyof StatusBoardFilters>(key: K, value: StatusBoardFilters[K]) {
    setFilters((prev) => ({ ...prev, [key]: value }));
  }

  // With no plans to show, the empty state says what to set up next, which depends on
  // whether a ready connector exists. Connector events re-run this through revision.
  const boardEmpty = data !== null && items.length === 0;
  const [setupStep, setSetupStep] = useState<FleetSetupStep>("unknown");
  useEffect(() => {
    if (!boardEmpty) {
      return;
    }
    let cancelled = false;
    void (async () => {
      try {
        const result = await createBrowserApiClient().GET("/api/v1/connectors");
        if (!cancelled) {
          setSetupStep(result.data ? statusBoardSetupStep(result.data.items) : "unknown");
        }
      } catch {
        if (!cancelled) {
          setSetupStep("unknown");
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [boardEmpty, revision]);

  const summary = data?.summary;
  const transitioningCount = summary ? summary.hibernating + summary.wakingUp : 0;

  return (
    <div className="stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">Environment Status Board</h1>
          <p className="page-subtitle">
            Live availability, phase, readiness, and upcoming transitions across your fleet.
          </p>
        </div>

        <div className="actions">
          <button
            type="button"
            className={`btn${filters.availableNowOnly ? " btn--active" : ""}`}
            aria-pressed={filters.availableNowOnly}
            onClick={() => updateFilter("availableNowOnly", !filters.availableNowOnly)}
          >
            Available now{summary ? ` (${summary.availableNow})` : ""}
          </button>
          <button
            type="button"
            className="btn"
            onClick={() => void loadBoard(true)}
            disabled={loading || refreshing}
          >
            {refreshing ? "Refreshing..." : "Refresh"}
          </button>
          <Link href="/plans/new" className="btn btn--primary">
            New Plan
          </Link>
        </div>
      </div>

      {summary ? (
        <section className="summary-strip" aria-label="Fleet status summary">
          <div className="summary-metric">
            <div className="summary-metric__label">Total plans</div>
            <div className="summary-metric__value">{summary.total}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Available now</div>
            <div className="summary-metric__value">{summary.availableNow}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Active</div>
            <div className="summary-metric__value">{summary.active}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Hibernated</div>
            <div className="summary-metric__value">{summary.hibernated}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Transitioning</div>
            <div className="summary-metric__value">{transitioningCount}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Suspended</div>
            <div className="summary-metric__value">{summary.suspended}</div>
          </div>
          <div className="summary-metric">
            <div className="summary-metric__label">Error</div>
            <div className="summary-metric__value">{summary.error}</div>
          </div>
        </section>
      ) : null}

      <FilterBar
        label="Filter status board"
        resultCount={filteredItems.length}
        totalCount={items.length}
        hasActiveFilters={activeFilterCount || groupBy !== "none"}
        onReset={() => {
          setFilters(DEFAULT_STATUS_BOARD_FILTERS);
          setGroupBy("none");
        }}
      >
        <FilterField id="sb-search" label="Search">
          <input
            id="sb-search"
            type="search"
            className="input"
            placeholder="Plan, target, cause..."
            value={filters.search}
            onChange={(event) => updateFilter("search", event.target.value)}
          />
        </FilterField>

        <FilterField id="sb-namespace" label="Namespace">
          <select
            id="sb-namespace"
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

        {facets.teams.length > 0 ? (
          <FilterField id="sb-team" label="Team">
            <select
              id="sb-team"
              className="select"
              value={filters.team}
              onChange={(event) => updateFilter("team", event.target.value)}
            >
              <option value="">All teams</option>
              {facets.teams.map((team) => (
                <option key={team} value={team}>
                  {team}
                </option>
              ))}
            </select>
          </FilterField>
        ) : null}

        {facets.envs.length > 0 ? (
          <FilterField id="sb-env" label="Environment">
            <select
              id="sb-env"
              className="select"
              value={filters.env}
              onChange={(event) => updateFilter("env", event.target.value)}
            >
              <option value="">All environments</option>
              {facets.envs.map((env) => (
                <option key={env} value={env}>
                  {env}
                </option>
              ))}
            </select>
          </FilterField>
        ) : null}

        <FilterField id="sb-connector" label="Connector">
          <select
            id="sb-connector"
            className="select"
            value={filters.connector}
            onChange={(event) => updateFilter("connector", event.target.value)}
          >
            <option value="">All connectors</option>
            {facets.connectors.map((connector) => (
              <option key={connector} value={connector}>
                {connector}
              </option>
            ))}
          </select>
        </FilterField>

        <FilterField id="sb-executor" label="Executor">
          <select
            id="sb-executor"
            className="select"
            value={filters.executor}
            onChange={(event) => updateFilter("executor", event.target.value)}
          >
            <option value="">All executors</option>
            {facets.executors.map((executor) => (
              <option key={executor} value={executor}>
                {executor}
              </option>
            ))}
          </select>
        </FilterField>

        <FilterField id="sb-phase" label="Phase">
          <select
            id="sb-phase"
            className="select"
            value={filters.phase}
            onChange={(event) => updateFilter("phase", event.target.value as PlanPhase | "")}
          >
            <option value="">All phases</option>
            {facets.phases.map((phase) => (
              <option key={phase} value={phase}>
                {phase}
              </option>
            ))}
          </select>
        </FilterField>

        <FilterField id="sb-group" label="Group by">
          <select
            id="sb-group"
            className="select"
            value={groupBy}
            onChange={(event) => setGroupBy(event.target.value as StatusBoardGroupBy)}
          >
            <option value="none">No grouping</option>
            <option value="namespace">Namespace</option>
            <option value="team">Team</option>
            <option value="env">Environment</option>
            <option value="phase">Phase</option>
          </select>
        </FilterField>
      </FilterBar>

      {error ? (
        <div className="banner banner--error" role="alert">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <div>
              <strong>
                {error.status === 403
                  ? "Access denied"
                  : error.status === 401
                    ? "Session expired"
                    : "Failed to load status board"}
              </strong>
              <p style={{ margin: "0.25rem 0 0" }}>{error.message}</p>
            </div>
            {error.status === 401 ? (
              <SignInAgainButton />
            ) : (
              <button type="button" className="btn btn--sm" onClick={() => void loadBoard(false)}>
                Retry
              </button>
            )}
          </div>
        </div>
      ) : null}

      {actionNotice ? (
        <div className="banner banner--success" role="status">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <span>{actionNotice}</span>
            <button type="button" className="btn btn--sm" onClick={() => setActionNotice("")}>
              Dismiss
            </button>
          </div>
        </div>
      ) : null}

      {loading && !data ? (
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading fleet status board</p>
          <p className="state-box__message">
            Fetching plans, readiness evaluations, and schedule projections from hibernator-api.
          </p>
        </div>
      ) : null}

      {!loading && !error && data && items.length === 0 ? <FleetSetupState step={setupStep} /> : null}

      {!loading && items.length > 0 && filteredItems.length === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No plans match the current filters</p>
          <p className="state-box__message">
            Adjust or clear your active filter criteria to view all {items.length} plans.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button
              type="button"
              className="btn"
              onClick={() => setFilters(DEFAULT_STATUS_BOARD_FILTERS)}
            >
              Clear filters
            </button>
          </div>
        </div>
      ) : null}

      {filteredItems.length > 0 ? (
        <div className="stack">
          {groups.map((group) => (
            <section key={group.key} aria-label={group.label}>
              {groupBy !== "none" ? (
                <h2 className="section-title">
                  {group.label} <span className="muted">({group.items.length})</span>
                </h2>
              ) : null}

              <div className="table-wrap">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th>Plan</th>
                      <th>Phase &amp; Cause</th>
                      <th>Readiness</th>
                      <th>Exceptions</th>
                      <th>Next Event</th>
                      <th>Targets</th>
                      <th>
                        <span className="sr-only">Actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {group.items.map((item) => (
                      <StatusBoardRow
                        key={`${item.namespace}/${item.name}`}
                        item={item}
                        expanded={Boolean(expandedRows[`${item.namespace}/${item.name}`])}
                        onToggle={() => toggleRow(`${item.namespace}/${item.name}`)}
                        onActionApplied={setActionNotice}
                      />
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          ))}
        </div>
      ) : null}
    </div>
  );
}

interface StatusBoardRowProps {
  item: StatusBoardItem;
  expanded: boolean;
  onToggle: () => void;
  onActionApplied: (message: string) => void;
}

function StatusBoardRow({ item, expanded, onToggle, onActionApplied }: StatusBoardRowProps) {
  const planHref = `/plans/${encodeURIComponent(item.namespace)}/${encodeURIComponent(item.name)}`;
  const team = getTeamLabel(item);
  const env = getEnvLabel(item);
  const activeExceptions = item.activeExceptions ?? [];

  return (
    <Fragment>
      <tr>
        <td>
          <div className="stack" style={{ gap: "0.3rem" }}>
            <div className="row">
              <Link href={planHref} style={{ fontWeight: 600 }}>
                {item.name}
              </Link>
              <span className="tag">{item.namespace}</span>
              {team ? <span className="tag">team: {team}</span> : null}
              {env ? <span className="tag">env: {env}</span> : null}
            </div>
            <div className="row">
              <OwnershipBadge ownership={item.ownership} showReference />
              <span className="muted mono" style={{ fontSize: "0.75rem" }}>
                {item.timezone}
              </span>
            </div>
          </div>
        </td>

        <td>
          <div className="stack" style={{ gap: "0.3rem" }}>
            <div className="row">
              <StatusBadge status={item.phase} />
              {item.availableNow ? <span className="tag">Available</span> : null}
              {item.controls?.suspended ?? item.suspend ? (
                <span className="tag tag--warn">Suspended</span>
              ) : null}
              {item.controls?.override ? (
                <span className="tag tag--warn">Override: {item.controls.override.target}</span>
              ) : null}
            </div>
            <div style={{ fontSize: "0.82rem" }}>{item.cause}</div>
            {item.controls?.suspended && item.controls.suspendUntil ? (
              <div className="muted" style={{ fontSize: "0.78rem" }}>
                Until <TimezoneTimestamp iso={item.controls.suspendUntil} planTimezone={item.timezone} inline />
                {item.controls.suspendReason ? `: ${item.controls.suspendReason}` : ""}
              </div>
            ) : null}
            {item.reason ? (
              <div className="muted" style={{ fontSize: "0.78rem" }}>
                {item.reason}
              </div>
            ) : null}
            {item.errorMessage ? (
              <div className="tag tag--error" style={{ whiteSpace: "normal" }}>
                {item.errorMessage}
              </div>
            ) : null}
          </div>
        </td>

        <td>
          <div className="stack" style={{ gap: "0.25rem" }}>
            <StatusBadge status={item.readiness.status} compact />
            <span className="muted" style={{ fontSize: "0.78rem" }}>
              {item.readiness.summary}
            </span>
          </div>
        </td>

        <td>
          {activeExceptions.length > 0 ? (
            <div className="stack" style={{ gap: "0.25rem" }}>
              {activeExceptions.map((exc) => (
                <div key={exc.name} className="row" style={{ gap: "0.3rem" }}>
                  <span className="tag tag--warn">{exc.type}</span>
                  <span style={{ fontSize: "0.82rem" }}>{exc.name}</span>
                </div>
              ))}
            </div>
          ) : (
            <span className="muted">None</span>
          )}
        </td>

        <td>
          {item.nextEvent ? (
            <div className="stack" style={{ gap: "0.2rem" }}>
              <div className="row" style={{ gap: "0.35rem" }}>
                <span className="tag">{item.nextEvent.operation}</span>
                <strong className="tabular-nums" style={{ fontSize: "0.82rem" }}>
                  {formatRelativeCountdown(item.nextEvent.inSeconds)}
                </strong>
              </div>
              <TimezoneTimestamp iso={item.nextEvent.time} planTimezone={item.timezone} />
              {item.nextEvent.exceptionName ? (
                <span className="muted" style={{ fontSize: "0.76rem" }}>
                  Exception: {item.nextEvent.exceptionName}
                </span>
              ) : item.nextEvent.cause ? (
                <span className="muted" style={{ fontSize: "0.76rem" }}>
                  {item.nextEvent.cause}
                </span>
              ) : null}
            </div>
          ) : (
            <span className="muted">No scheduled transition</span>
          )}
        </td>

        <td>
          <button
            type="button"
            className="btn btn--sm"
            aria-expanded={expanded}
            onClick={onToggle}
          >
            {expanded
              ? "Hide targets"
              : `${item.targets.length} target${item.targets.length === 1 ? "" : "s"}`}
          </button>
        </td>

        <td>
          <PlanActionsMenu
            namespace={item.namespace}
            name={item.name}
            planTimezone={item.timezone}
            context={planActionContextFromBoardItem(item)}
            onApplied={(result) => onActionApplied(result.message)}
          />
        </td>
      </tr>

      {expanded ? (
        <tr>
          <td colSpan={7} style={{ background: "var(--bg-subtle)" }}>
            {item.targets.length === 0 ? (
              <span className="muted">No targets configured for this plan.</span>
            ) : (
              <div className="table-wrap">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th>Target</th>
                      <th>Executor</th>
                      <th>Connector</th>
                      <th>Execution State</th>
                      <th>Readiness</th>
                      <th>Details</th>
                    </tr>
                  </thead>
                  <tbody>
                    {item.targets.map((target) => (
                      <tr key={target.name}>
                        <td className="mono">{target.name}</td>
                        <td>
                          <span className="tag">{target.executor}</span>
                        </td>
                        <td className="mono">
                          {target.connector.kind}/{target.connector.name}
                        </td>
                        <td>
                          {target.state ? (
                            <div className="row">
                              <StatusBadge status={target.state} compact />
                              {typeof target.attempts === "number" && target.attempts > 0 ? (
                                <span className="muted tabular-nums" style={{ fontSize: "0.76rem" }}>
                                  attempts: {target.attempts}
                                </span>
                              ) : null}
                            </div>
                          ) : (
                            <span className="muted">Idle</span>
                          )}
                        </td>
                        <td>
                          {target.readiness ? (
                            <StatusBadge status={target.readiness.status} compact />
                          ) : (
                            <span className="muted">Unknown</span>
                          )}
                        </td>
                        <td>
                          <span className="muted" style={{ fontSize: "0.8rem" }}>
                            {target.message || target.readiness?.message || "No active alerts"}
                          </span>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </td>
        </tr>
      ) : null}
    </Fragment>
  );
}
