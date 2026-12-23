"use client";

import { AppLink } from "@/components/app-link";
import { Suspense, useCallback, useEffect, useMemo, useState } from "react";
import { useSearchParams } from "next/navigation";
import { FilterBar, FilterField } from "@/components/filter-bar";
import { useFleetEvents } from "@/components/fleet-events-context";
import { TimezoneTimestamp, formatRelativeCountdown } from "@/components/timezone-timestamp";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type ParsedApiError,
  type ScheduleEventOperation,
  type UpcomingEventsResponse,
} from "@/lib/api/types";
import { useDebouncedValue, useLatestRequest } from "@/lib/hooks/latest-request";

const LIMIT_OPTIONS = [10, 25, 50, 100] as const;

function OperationBadge({ operation }: { operation: ScheduleEventOperation }) {
  const tone = operation === "WakeUp" ? "active" : "hibernated";
  const label = operation === "WakeUp" ? "Wake Up" : "Hibernate";

  return (
    <span className={`status-badge status-badge--${tone}`} data-operation={operation}>
      <span className="status-badge__dot" aria-hidden="true" />
      <span>{label}</span>
    </span>
  );
}

function UpcomingEventsContent() {
  const searchParams = useSearchParams();
  const urlNamespace = searchParams.get("namespace") ?? "";
  const urlPlan = searchParams.get("plan") ?? "";

  const { revision } = useFleetEvents();
  const [namespaceFilter, setNamespaceFilter] = useState(urlNamespace);
  const [planFilter, setPlanFilter] = useState(urlPlan);
  const [limit, setLimit] = useState<number>(25);
  const [data, setData] = useState<UpcomingEventsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const debouncedNamespace = useDebouncedValue(namespaceFilter.trim());
  const debouncedPlan = useDebouncedValue(planFilter.trim());
  const beginRequest = useLatestRequest();

  useEffect(() => {
    setNamespaceFilter(urlNamespace);
    setPlanFilter(urlPlan);
  }, [urlNamespace, urlPlan]);

  const loadUpcoming = useCallback(
    async (isBackground = false) => {
      const signal = beginRequest();
      if (isBackground) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }

      const query: { namespace?: string; plan?: string; limit?: number } = { limit };
      if (debouncedNamespace) {
        query.namespace = debouncedNamespace;
      }
      if (debouncedPlan) {
        query.plan = debouncedPlan;
      }

      try {
        const client = createBrowserApiClient();
        const result = await client.GET("/api/v1/events/upcoming", {
          params: { query },
          signal,
        });
        if (signal.aborted) {
          return;
        }
        if (result.error || !result.data) {
          setError(parseApiError(result.error, result.response.status));
          return;
        }
        setData(result.data);
        setError(null);
      } catch {
        if (signal.aborted) {
          return;
        }
        setError({
          status: 0,
          code: "network_error",
          message: "Unable to load upcoming schedule events. Check connectivity and retry.",
        });
      } finally {
        // A superseded request leaves the loading flags to the request that replaced it.
        if (!signal.aborted) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [debouncedNamespace, debouncedPlan, limit, beginRequest],
  );

  useEffect(() => {
    void loadUpcoming(data !== null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [revision, loadUpcoming]);

  const events = data?.events ?? [];
  const hasFilters = Boolean(namespaceFilter.trim() || planFilter.trim() || limit !== 25);
  const filtersApplied = Boolean(debouncedNamespace || debouncedPlan);
  const timelineHref = useMemo(() => {
    const params = new URLSearchParams();
    if (namespaceFilter.trim()) {
      params.set("namespace", namespaceFilter.trim());
    }
    if (planFilter.trim()) {
      params.set("plan", planFilter.trim());
    }
    const qs = params.toString();
    return qs ? `/timeline?${qs}` : "/timeline";
  }, [namespaceFilter, planFilter]);

  return (
    <div className="stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">Upcoming Events Feed</h1>
          <p className="page-subtitle">
            Chronological schedule transitions across your fleet with relative countdowns and dual timezones.
          </p>
        </div>

        <div className="actions">
          <button
            type="button"
            className="btn"
            onClick={() => void loadUpcoming(true)}
            disabled={loading || refreshing}
          >
            {refreshing ? "Refreshing..." : "Refresh"}
          </button>
          <AppLink href={timelineHref} className="btn">
            Open Timeline
          </AppLink>
        </div>
      </div>

      <FilterBar
        label="Filter upcoming events"
        resultCount={data ? events.length : undefined}
        hasActiveFilters={hasFilters}
        onReset={() => {
          setNamespaceFilter("");
          setPlanFilter("");
          setLimit(25);
        }}
      >
        <FilterField id="up-namespace" label="Namespace">
          <input
            id="up-namespace"
            type="text"
            className="input"
            placeholder="All namespaces"
            value={namespaceFilter}
            onChange={(event) => setNamespaceFilter(event.target.value)}
          />
        </FilterField>

        <FilterField id="up-plan" label="Plan name">
          <input
            id="up-plan"
            type="text"
            className="input"
            placeholder="All plans"
            value={planFilter}
            onChange={(event) => setPlanFilter(event.target.value)}
          />
        </FilterField>

        <FilterField id="up-limit" label="Max events">
          <select
            id="up-limit"
            className="select"
            value={limit}
            onChange={(event) => setLimit(Number(event.target.value))}
          >
            {LIMIT_OPTIONS.map((option) => (
              <option key={option} value={option}>
                {option} events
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
                {error.status === 403 ? "Access denied" : "Failed to load upcoming events"}
              </strong>
              <p style={{ margin: "0.25rem 0 0" }}>
                {error.message}
                {data ? " Showing the last loaded events." : null}
              </p>
            </div>
            <button type="button" className="btn btn--sm" onClick={() => void loadUpcoming(false)}>
              Retry
            </button>
          </div>
        </div>
      ) : null}

      {loading && !data ? (
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading upcoming transitions</p>
          <p className="state-box__message">
            Evaluating upcoming hibernate and wakeup events across visible plans.
          </p>
        </div>
      ) : null}

      {!loading && !error && events.length === 0 ? (
        <div className="state-box">
          <p className="state-box__title">No upcoming schedule events</p>
          <p className="state-box__message">
            {filtersApplied
              ? `No scheduled hibernate or wakeup transitions match the current filter${
                  debouncedNamespace && debouncedPlan
                    ? ` (${debouncedNamespace}/${debouncedPlan})`
                    : debouncedPlan
                      ? ` (plan "${debouncedPlan}")`
                      : ` (namespace "${debouncedNamespace}")`
                }.`
              : "No active plans have scheduled transitions in the upcoming window."}
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            {filtersApplied ? (
              <button
                type="button"
                className="btn"
                onClick={() => {
                  setNamespaceFilter("");
                  setPlanFilter("");
                }}
              >
                Clear filters
              </button>
            ) : (
              <AppLink href="/" className="btn">
                Back to Status Board
              </AppLink>
            )}
          </div>
        </div>
      ) : null}

      {events.length > 0 ? (
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Countdown</th>
                <th>Operation</th>
                <th>Plan</th>
                <th>Cause</th>
                <th>Scheduled Time</th>
              </tr>
            </thead>
            <tbody>
              {events.map((event, idx) => {
                const planHref = `/plans/${encodeURIComponent(event.planNamespace)}/${encodeURIComponent(event.planName)}`;
                return (
                  <tr key={`${event.planNamespace}/${event.planName}/${event.time}/${idx}`}>
                    <td className="tabular-nums" style={{ fontWeight: 600, whiteSpace: "nowrap" }}>
                      {formatRelativeCountdown(event.inSeconds)}
                    </td>
                    <td>
                      <OperationBadge operation={event.operation} />
                    </td>
                    <td>
                      <div className="row">
                        <AppLink href={planHref} style={{ fontWeight: 600 }}>
                          {event.planName}
                        </AppLink>
                        <span className="tag">{event.planNamespace}</span>
                      </div>
                    </td>
                    <td>
                      <div className="row">
                        <span>{event.cause}</span>
                        {event.exceptionName ? (
                          <span className="tag tag--warn">Exception: {event.exceptionName}</span>
                        ) : (
                          <span className="tag">Base schedule</span>
                        )}
                      </div>
                    </td>
                    <td>
                      <TimezoneTimestamp iso={event.time} planTimezone={event.timezone} />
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

export default function UpcomingEventsPage() {
  // useSearchParams needs a Suspense boundary for static rendering.
  return (
    <Suspense
      fallback={
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading upcoming transitions</p>
          <p className="state-box__message">
            Preparing chronological schedule transitions.
          </p>
        </div>
      }
    >
      <UpcomingEventsContent />
    </Suspense>
  );
}
