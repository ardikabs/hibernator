"use client";

import Link from "next/link";
import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import { Combobox } from "@/components/combobox";
import { FilterBar, FilterField } from "@/components/filter-bar";
import { FleetSetupState, type FleetSetupStep } from "@/components/fleet-setup-state";
import { useFleetEvents } from "@/components/fleet-events-context";
import { InfoHint } from "@/components/info-hint";
import { OwnershipBadge } from "@/components/ownership-badge";
import { PaginationBar } from "@/components/pagination-bar";
import { PlanActionsMenu } from "@/components/plan-actions-menu";
import { SignInAgainButton } from "@/components/sign-out-button";
import { StatusBadge } from "@/components/status-badge";
import { TimezoneTimestamp, formatRelativeCountdown } from "@/components/timezone-timestamp";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type FleetSummary,
  type PlanPhase,
  type StatusBoardFacets,
  type StatusBoardItem,
} from "@/lib/api/types";
import { useDebouncedValue } from "@/lib/hooks/latest-request";
import {
  useChunkedPagination,
  useFilteredFleetRevision,
  type ChunkFetcher,
} from "@/lib/hooks/use-chunked-pagination";
import { formatHourlyUSD, formatMonthlyUSD } from "@/lib/views/cost";
import {
  DEFAULT_STATUS_BOARD_FILTERS,
  getEnvLabel,
  getTeamLabel,
  groupStatusBoardItems,
  hasActiveStatusBoardFilters,
  type StatusBoardFilters,
  type StatusBoardGroupBy,
} from "@/lib/views/status-board";
import { facetOptions } from "@/lib/forms/combobox";
import { statusBoardSetupStep } from "@/lib/views/connectors";
import { planActionContextFromBoardItem } from "@/lib/views/plan-actions";

interface StatusBoardMeta {
  summary: FleetSummary;
  facets: StatusBoardFacets;
}

const EMPTY_STATUS_BOARD_FACETS: StatusBoardFacets = {
  namespaces: [],
  teams: [],
  envs: [],
  connectors: [],
  executors: [],
  phases: [],
};

const BOARD_EVENT_PREFIXES = ["plan.", "exception."] as const;
const EMPTY_BOARD_EVENT_PREFIXES = ["plan.", "exception.", "connector."] as const;

export default function StatusBoardPage() {
  const { revision, lastEvent } = useFleetEvents();
  const [filters, setFilters] = useState<StatusBoardFilters>(DEFAULT_STATUS_BOARD_FILTERS);
  const [groupBy, setGroupBy] = useState<StatusBoardGroupBy>("none");
  const [expandedRows, setExpandedRows] = useState<Record<string, boolean>>({});
  // The last plan action's outcome; the row itself refreshes when the fleet event arrives.
  const [actionNotice, setActionNotice] = useState<string>("");

  const debouncedSearch = useDebouncedValue(filters.search.trim(), 300);

  const filterKey = useMemo(
    () =>
      JSON.stringify({
        search: debouncedSearch,
        namespace: filters.namespace,
        team: filters.team,
        env: filters.env,
        connector: filters.connector,
        executor: filters.executor,
        phase: filters.phase,
        availableNowOnly: filters.availableNowOnly,
        groupBy,
      }),
    [
      debouncedSearch,
      filters.namespace,
      filters.team,
      filters.env,
      filters.connector,
      filters.executor,
      filters.phase,
      filters.availableNowOnly,
      groupBy,
    ],
  );

  const fetchChunk = useCallback<ChunkFetcher<StatusBoardItem, StatusBoardMeta>>(
    async ({ limit, offset, signal }) => {
      const client = createBrowserApiClient();
      const query: {
        namespace?: string;
        phase?: PlanPhase;
        availableNow?: boolean;
        team?: string;
        env?: string;
        connector?: string;
        executor?: string;
        search?: string;
        groupBy?: StatusBoardGroupBy;
        limit: number;
        offset: number;
      } = { limit, offset };

      if (filters.namespace) {
        query.namespace = filters.namespace;
      }
      if (filters.phase) {
        query.phase = filters.phase;
      }
      if (filters.availableNowOnly) {
        query.availableNow = true;
      }
      if (filters.team) {
        query.team = filters.team;
      }
      if (filters.env) {
        query.env = filters.env;
      }
      if (filters.connector) {
        query.connector = filters.connector;
      }
      if (filters.executor) {
        query.executor = filters.executor;
      }
      if (debouncedSearch) {
        query.search = debouncedSearch;
      }
      if (groupBy !== "none") {
        query.groupBy = groupBy;
      }

      const result = await client.GET("/api/v1/status-board", {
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
    [
      debouncedSearch,
      filters.namespace,
      filters.phase,
      filters.availableNowOnly,
      filters.team,
      filters.env,
      filters.connector,
      filters.executor,
      groupBy,
    ],
  );

  const [boardEmpty, setBoardEmpty] = useState(false);
  const ssePrefixes = boardEmpty ? EMPTY_BOARD_EVENT_PREFIXES : BOARD_EVENT_PREFIXES;
  const refreshRevision = useFilteredFleetRevision(revision, lastEvent, ssePrefixes);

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
  } = useChunkedPagination<StatusBoardItem, StatusBoardMeta>({
    filterKey,
    fetchChunk,
    refreshRevision,
    networkErrorMessage:
      "Unable to reach the Hibernator API. Check your network connection and retry.",
  });

  const summary = meta?.summary;
  const facets = meta?.facets ?? EMPTY_STATUS_BOARD_FACETS;

  const isBoardEmpty = loaded && summary !== undefined && summary.total === 0;
  useEffect(() => {
    setBoardEmpty(isBoardEmpty);
  }, [isBoardEmpty]);

  const namespaceOptions = useMemo(
    () => facetOptions(facets.namespaces, "All namespaces"),
    [facets.namespaces],
  );
  const teamOptions = useMemo(() => facetOptions(facets.teams, "All teams"), [facets.teams]);
  const envOptions = useMemo(
    () => facetOptions(facets.envs, "All environments"),
    [facets.envs],
  );
  const connectorOptions = useMemo(
    () => facetOptions(facets.connectors, "All connectors"),
    [facets.connectors],
  );
  const groups = useMemo(() => groupStatusBoardItems(items, groupBy), [items, groupBy]);
  const activeFilterCount = hasActiveStatusBoardFilters(filters);

  function toggleRow(key: string) {
    setExpandedRows((prev) => ({ ...prev, [key]: !prev[key] }));
  }

  function updateFilter<K extends keyof StatusBoardFilters>(key: K, value: StatusBoardFilters[K]) {
    setFilters((prev) => ({ ...prev, [key]: value }));
  }

  // With no plans to show, the empty state says what to set up next, which depends on
  // whether a ready connector exists. Connector events re-run this through refreshRevision.
  const [setupStep, setSetupStep] = useState<FleetSetupStep>("unknown");
  useEffect(() => {
    if (!isBoardEmpty) {
      return;
    }
    let cancelled = false;
    void (async () => {
      try {
        const result = await createBrowserApiClient().GET("/api/v1/connectors", {
          params: { query: { limit: 500 } },
        });
        if (!cancelled) {
          if (!result.data) {
            setSetupStep("unknown");
          } else if (result.data.summary.ready > 0) {
            setSetupStep("plan");
          } else if (result.data.summary.total === 0) {
            setSetupStep("connector");
          } else {
            setSetupStep(statusBoardSetupStep(result.data.items));
          }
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
  }, [isBoardEmpty, refreshRevision]);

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
            onClick={refresh}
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
          {summary.costProjection ? (
            <div className="summary-metric">
              <div className="summary-metric__label summary-metric__label--hinted">
                <span>Est. monthly savings</span>
                <InfoHint label="estimated monthly savings">
                  Compute cost avoided per month, summed across plans. Per plan: the AWS On-Demand
                  hourly price of what was running at its last hibernation, × scheduled off-hours
                  per week, × 30/7. Only the base schedule counts; exceptions are not reflected.
                  Excludes storage, snapshots and RI/Savings Plan discounts. Plans without a
                  captured snapshot are left out.
                </InfoHint>
              </div>
              <div className="summary-metric__value tabular-nums">
                {summary.costProjection.estimatedPlans > 0
                  ? formatMonthlyUSD(summary.costProjection.projectedMonthlyUSD)
                  : "—"}
              </div>
              <div className="field__hint" style={{ marginTop: "0.15rem" }}>
                {summary.costProjection.estimatedPlans > 0
                  ? `${summary.costProjection.estimatedPlans}/${summary.costProjection.totalPlans} plans estimable`
                  : "Awaiting snapshots"}
              </div>
            </div>
          ) : null}
        </section>
      ) : null}

      <FilterBar
        label="Filter status board"
        resultCount={loaded ? pagination.total : undefined}
        totalCount={loaded && summary ? summary.total : undefined}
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

        <Combobox
          strict
          label="Namespace"
          value={filters.namespace}
          options={namespaceOptions}
          onChange={(value) => updateFilter("namespace", value)}
        />

        {facets.teams.length > 0 ? (
          <Combobox
            strict
            label="Team"
            value={filters.team}
            options={teamOptions}
            onChange={(value) => updateFilter("team", value)}
          />
        ) : null}

        {facets.envs.length > 0 ? (
          <Combobox
            strict
            label="Environment"
            value={filters.env}
            options={envOptions}
            onChange={(value) => updateFilter("env", value)}
          />
        ) : null}

        <Combobox
          strict
          label="Connector"
          value={filters.connector}
          options={connectorOptions}
          onChange={(value) => updateFilter("connector", value)}
        />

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
              <button type="button" className="btn btn--sm" onClick={refresh}>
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

      {loading && !loaded ? (
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading fleet status board</p>
          <p className="state-box__message">
            Fetching plans, readiness evaluations, and schedule projections from hibernator-api.
          </p>
        </div>
      ) : null}

      {!loading && !error && isBoardEmpty ? <FleetSetupState step={setupStep} /> : null}

      {!loading && !loadingChunk && !error && loaded && !isBoardEmpty && pagination.total === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No plans match the current filters</p>
          <p className="state-box__message">
            Adjust or clear your active filter criteria to view all {summary?.total ?? 0} plans.
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button
              type="button"
              className="btn"
              onClick={() => {
                setFilters(DEFAULT_STATUS_BOARD_FILTERS);
                setGroupBy("none");
              }}
            >
              Clear filters
            </button>
          </div>
        </div>
      ) : null}

      {items.length > 0 ? (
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
              {item.costSummary &&
              item.costSummary.estimatedTargets > 0 &&
              item.costSummary.hourlySavingsUSD > 0 ? (
                <span
                  className="tag tag--ok tabular-nums"
                  title={`Best-effort AWS On-Demand compute estimate: ${formatHourlyUSD(item.costSummary.hourlySavingsUSD)}${item.costSummary.region ? ` (${item.costSummary.region})` : ""}`}
                >
                  {formatMonthlyUSD(item.costSummary.projectedMonthlyUSD)}
                </span>
              ) : null}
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
