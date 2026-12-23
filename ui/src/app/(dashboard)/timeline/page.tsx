"use client";

import { AppLink } from "@/components/app-link";
import { Suspense, useCallback, useEffect, useMemo, useState } from "react";
import { useSearchParams } from "next/navigation";
import { FilterBar, FilterField } from "@/components/filter-bar";
import { useFleetEvents } from "@/components/fleet-events-context";
import { GanttTimeline } from "@/components/gantt-timeline";
import { createBrowserApiClient } from "@/lib/api/client";
import { parseApiError, type ParsedApiError, type TimelineResponse } from "@/lib/api/types";
import { useDebouncedValue, useLatestRequest } from "@/lib/hooks/latest-request";
import { computeTimelineBounds, type TimelineRangeKey } from "@/lib/views/timeline";

function TimelineContent() {
  const searchParams = useSearchParams();
  const urlNamespace = searchParams.get("namespace") ?? "";
  const urlPlan = searchParams.get("plan") ?? "";

  const { revision } = useFleetEvents();
  const [range, setRange] = useState<TimelineRangeKey>("7d");
  const [namespaceFilter, setNamespaceFilter] = useState(urlNamespace);
  const [planFilter, setPlanFilter] = useState(urlPlan);
  const [data, setData] = useState<TimelineResponse | null>(null);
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

  const loadTimeline = useCallback(
    async (isBackground = false) => {
      const signal = beginRequest();
      if (isBackground) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }

      const bounds = computeTimelineBounds(range);
      const query: {
        from: string;
        to: string;
        namespace?: string;
        plan?: string;
      } = {
        from: bounds.from,
        to: bounds.to,
      };
      if (debouncedNamespace) {
        query.namespace = debouncedNamespace;
      }
      if (debouncedPlan) {
        query.plan = debouncedPlan;
      }

      try {
        const client = createBrowserApiClient();
        const result = await client.GET("/api/v1/timeline", {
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
          message: "Unable to load fleet schedule timeline. Check connectivity and retry.",
        });
      } finally {
        // A superseded request leaves the loading flags to the request that replaced it.
        if (!signal.aborted) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [range, debouncedNamespace, debouncedPlan, beginRequest],
  );

  useEffect(() => {
    void loadTimeline(data !== null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [revision, loadTimeline]);

  const plans = useMemo(() => data?.plans ?? [], [data]);
  // hasFilters follows what is typed, so Reset enables at once. filtersApplied
  // follows what the loaded data was fetched with, which is what the empty
  // state describes.
  const hasFilters = Boolean(namespaceFilter.trim() || planFilter.trim());
  const filtersApplied = Boolean(debouncedNamespace || debouncedPlan);
  const upcomingHref = useMemo(() => {
    const params = new URLSearchParams();
    if (namespaceFilter.trim()) {
      params.set("namespace", namespaceFilter.trim());
    }
    if (planFilter.trim()) {
      params.set("plan", planFilter.trim());
    }
    const qs = params.toString();
    return qs ? `/upcoming?${qs}` : "/upcoming";
  }, [namespaceFilter, planFilter]);

  return (
    <div className="stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">Fleet Schedule Timeline</h1>
          <p className="page-subtitle">
            Projected active and hibernation windows across plans, layered with active schedule exceptions.
          </p>
        </div>

        <div className="actions">
          <button
            type="button"
            className="btn"
            onClick={() => void loadTimeline(true)}
            disabled={loading || refreshing}
          >
            {refreshing ? "Refreshing..." : "Refresh"}
          </button>
          <AppLink href={upcomingHref} className="btn">
            Upcoming Events
          </AppLink>
          <AppLink href="/exceptions/new" className="btn">
            New Exception
          </AppLink>
        </div>
      </div>

      <FilterBar
        label="Filter timeline"
        resultCount={data ? plans.length : undefined}
        hasActiveFilters={hasFilters}
        onReset={() => {
          setNamespaceFilter("");
          setPlanFilter("");
        }}
      >
        <FilterField id="tl-namespace" label="Namespace">
          <input
            id="tl-namespace"
            type="text"
            className="input"
            placeholder="All namespaces"
            value={namespaceFilter}
            onChange={(event) => setNamespaceFilter(event.target.value)}
          />
        </FilterField>

        <FilterField id="tl-plan" label="Plan name">
          <input
            id="tl-plan"
            type="text"
            className="input"
            placeholder="All plans"
            value={planFilter}
            onChange={(event) => setPlanFilter(event.target.value)}
          />
        </FilterField>
      </FilterBar>

      {error ? (
        <div className="banner banner--error" role="alert">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <div>
              <strong>
                {error.status === 403 ? "Access denied" : "Failed to load timeline"}
              </strong>
              <p style={{ margin: "0.25rem 0 0" }}>
                {error.message}
                {data ? " Showing the last loaded timeline." : null}
              </p>
            </div>
            <button type="button" className="btn btn--sm" onClick={() => void loadTimeline(false)}>
              Retry
            </button>
          </div>
        </div>
      ) : null}

      {loading && !data ? (
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading schedule timeline</p>
          <p className="state-box__message">
            Computing effective schedule windows and exception overlays for your visible plans.
          </p>
        </div>
      ) : null}

      {!loading && !error && data && plans.length === 0 ? (
        <div className="state-box">
          <p className="state-box__title">
            {filtersApplied ? "No plans match the timeline filter" : "No plans available for timeline"}
          </p>
          <p className="state-box__message">
            {filtersApplied
              ? "Clear the namespace or plan name filter to view projected fleet schedules."
              : "Create a HibernatePlan with an off-hours schedule to inspect projected windows here."}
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
              <AppLink href="/plans/new" className="btn btn--primary">
                Create HibernatePlan
              </AppLink>
            )}
          </div>
        </div>
      ) : null}

      {data && plans.length > 0 ? (
        <GanttTimeline
          from={data.from}
          to={data.to}
          plans={plans}
          range={range}
          onRangeChange={setRange}
        />
      ) : null}
    </div>
  );
}

export default function TimelinePage() {
  // useSearchParams needs a Suspense boundary for static rendering.
  return (
    <Suspense
      fallback={
        <div className="state-box" role="status" aria-live="polite">
          <p className="state-box__title">Loading schedule timeline</p>
          <p className="state-box__message">
            Preparing projected fleet schedule windows.
          </p>
        </div>
      }
    >
      <TimelineContent />
    </Suspense>
  );
}
