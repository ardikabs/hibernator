"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type ParsedApiError,
  type PlanCostProjection,
} from "@/lib/api/types";
import { useLatestRequest } from "@/lib/hooks/latest-request";
import {
  aggregateCostUnits,
  describeSpotPricing,
  describeFreshness,
  describePricingNotices,
  describePriceSource,
  describeTargetCostStatus,
  formatConnectorRef,
  formatHourlyUSD,
  formatHours,
  formatMonthlyUSD,
  formatUSD,
} from "@/lib/views/cost";
import { InfoHint } from "./info-hint";
import { TimezoneTimestamp } from "./timezone-timestamp";

export interface CostProjectionViewProps {
  planTimezone: string;
  loading: boolean;
  refreshing?: boolean;
  data: PlanCostProjection | null;
  error: ParsedApiError | null;
  selectedRegion: string;
  onRegionChange: (region: string) => void;
  onRetry?: () => void;
}

/** Pure presentational view for plan cost projections; CostProjectionPanel handles fetching. */
export function CostProjectionView({
  planTimezone,
  loading,
  refreshing = false,
  data,
  error,
  selectedRegion,
  onRegionChange,
  onRetry,
}: CostProjectionViewProps) {
  const regions = data?.supportedRegions ?? [];
  const pricingNotices = data
    ? describePricingNotices(data.pricingData, data.estimatedTargets)
    : [];

  return (
    <section className="panel" aria-labelledby="cost-projection-heading">
      <div className="panel__header">
        <div>
          <div className="row" style={{ gap: "0.5rem" }}>
            <h2 id="cost-projection-heading" className="section-title" style={{ margin: 0 }}>
              Estimated Savings Opportunity
            </h2>
            {data ? (
              <span className={data.dataFreshness === "live" ? "tag tag--ok" : "tag"}>
                {describeFreshness(data.dataFreshness)}
              </span>
            ) : null}
          </div>
          <p className="field__hint" style={{ margin: "0.2rem 0 0" }}>
            {data
              ? `${data.estimatedTargets} of ${data.totalTargets} target${data.totalTargets === 1 ? "" : "s"} estimable · best-effort AWS compute estimate`
              : "Best-effort AWS compute projection derived from captured restore data."}
          </p>
        </div>

        <div className="row" style={{ gap: "0.5rem" }}>
          {regions.length > 0 ? (
            <label className="row" style={{ gap: "0.4rem", fontSize: "0.8rem" }}>
              <span className="muted">Pricing region</span>
              <select
                aria-label="Pricing region"
                title={`Auto prices each target in its own connector's region. ${data?.defaultRegion ?? "us-east-1"} is used only when a connector has no known region.`}
                className="select"
                value={selectedRegion}
                disabled={loading || refreshing}
                onChange={(event) => onRegionChange(event.target.value)}
              >
                <option value="">
                  Auto · per target connector region
                </option>
                {regions.map((region) => (
                  <option key={region} value={region}>
                    {region}
                  </option>
                ))}
              </select>
            </label>
          ) : null}
        </div>
      </div>

      {error ? (
        <div className="banner banner--error" role="alert">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <div>
              <strong>Unable to calculate cost projection</strong>
              <p style={{ margin: "0.25rem 0 0" }}>{error.message}</p>
            </div>
            {onRetry ? (
              <button type="button" className="btn btn--sm" onClick={onRetry}>
                Retry
              </button>
            ) : null}
          </div>
        </div>
      ) : loading && !data ? (
        <p className="muted" style={{ margin: 0 }}>
          Calculating cost projection...
        </p>
      ) : data ? (
        <div className="stack" style={{ gap: "1rem" }}>
          {pricingNotices.length > 0 ? (
            <div className="banner banner--info" role="status">
              {pricingNotices.map((notice) => (
                <p key={notice} style={{ margin: 0 }}>
                  {notice}
                </p>
              ))}
            </div>
          ) : null}

          <div className="summary-strip" aria-label="Cost projection metrics">
            <div className="summary-metric">
              <div className="summary-metric__label summary-metric__label--hinted">
                <span>Est. hourly savings</span>
                <InfoHint label="estimated hourly savings">
                  Compute cost avoided per hour while the plan is hibernated: the AWS
                  price of every billable resource in the last restore snapshot (instance type ×
                  quantity), priced for the target&apos;s region.
                </InfoHint>
              </div>
              <div className="summary-metric__value tabular-nums">
                {data.estimatedTargets > 0 ? formatHourlyUSD(data.hourlySavingsUSD) : "—"}
              </div>
              <div className="field__hint" style={{ marginTop: "0.2rem" }}>
                While hibernated
              </div>
            </div>

            <div className="summary-metric">
              <div className="summary-metric__label summary-metric__label--hinted">
                <span>Projected / week</span>
                <InfoHint label="projected weekly savings">
                  Hourly savings × the hours per week the base schedule keeps the plan hibernated.
                  Overnight windows are counted across the weekend when the wake-up does not run on
                  those days. Exceptions are not included.
                </InfoHint>
              </div>
              <div className="summary-metric__value tabular-nums">
                {data.estimatedTargets > 0 ? `~${formatUSD(data.projectedWeeklyUSD)}` : "—"}
              </div>
              <div className="field__hint" style={{ marginTop: "0.2rem" }}>
                {formatHours(data.scheduledOffHoursPerWeek)}/wk scheduled off-hours
              </div>
            </div>

            <div className="summary-metric">
              <div className="summary-metric__label summary-metric__label--hinted">
                <span>Projected / month</span>
                <InfoHint label="projected monthly savings">
                  The weekly projection scaled to a 30-day month (× 30/7). It reflects the typical
                  base schedule, so an active Extend or Suspend exception does not change it.
                </InfoHint>
              </div>
              <div className="summary-metric__value tabular-nums">
                {data.estimatedTargets > 0 ? formatMonthlyUSD(data.projectedMonthlyUSD) : "—"}
              </div>
              <div className="field__hint" style={{ marginTop: "0.2rem" }}>
                30-day schedule estimate
              </div>
            </div>

            {data.currentCycle ? (
              <>
                <div className="summary-metric">
                  <div className="summary-metric__label summary-metric__label--hinted">
                    <span>Saved this cycle</span>
                    <InfoHint label="saved this cycle">
                      Hourly savings × the hours since the current hibernation finished. Shown only
                      while the plan is hibernated and the snapshot is live.
                    </InfoHint>
                  </div>
                  <div className="summary-metric__value tabular-nums">
                    ~{formatUSD(data.currentCycle.savedSoFarUSD)}
                  </div>
                  <div className="field__hint" style={{ marginTop: "0.2rem" }}>
                    {formatHours(data.currentCycle.elapsedHours)} elapsed
                  </div>
                </div>

                {typeof data.currentCycle.projectedCycleUSD === "number" ? (
                  <div className="summary-metric">
                    <div className="summary-metric__label summary-metric__label--hinted">
                      <span>Projected until wakeup</span>
                      <InfoHint label="projected savings until wakeup">
                        Hourly savings × the full length of the current hibernation, from when it
                        finished to the next scheduled wake-up. Unlike the weekly and monthly
                        figures, active exceptions move this wake-up time.
                      </InfoHint>
                    </div>
                    <div className="summary-metric__value tabular-nums">
                      ~{formatUSD(data.currentCycle.projectedCycleUSD)}
                    </div>
                    <div className="field__hint" style={{ marginTop: "0.2rem" }}>
                      {typeof data.currentCycle.projectedCycleHours === "number"
                        ? `${formatHours(data.currentCycle.projectedCycleHours)} full cycle`
                        : "Current hibernation window"}
                    </div>
                  </div>
                ) : null}
              </>
            ) : null}
          </div>

          {data.targets.length > 0 ? (
            <div className="table-wrap">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>Target</th>
                    <th>Executor</th>
                    <th>Coverage</th>
                    <th>Region</th>
                    <th>Captured SKUs</th>
                    <th>Hourly</th>
                    <th>Monthly Est.</th>
                  </tr>
                </thead>
                <tbody>
                  {data.targets.map((target) => {
                    const badge = describeTargetCostStatus(target.status);
                    const units = aggregateCostUnits(target.units ?? []);
                    return (
                      <tr key={target.target}>
                        <td className="mono">{target.target}</td>
                        <td>
                          <span className="tag">{target.executor}</span>
                        </td>
                        <td>
                          <span className={badge.tagClass}>{badge.label}</span>
                        </td>
                        <td className="mono">
                          <div className="stack" style={{ gap: "0.15rem" }}>
                            {target.region ? (
                              <span>{target.region}</span>
                            ) : (
                              <span className="muted">—</span>
                            )}
                            {target.fallbackRegion ? (
                              <span className="muted" style={{ fontSize: "0.72rem" }}>
                                fallback: {target.fallbackRegion}
                              </span>
                            ) : null}
                            {target.connector ? (
                              <span
                                className="muted"
                                style={{ fontSize: "0.72rem" }}
                                title={`${target.connector.kind} ${formatConnectorRef(target.connector)}`}
                              >
                                via {target.connector.kind} {formatConnectorRef(target.connector)}
                              </span>
                            ) : null}
                          </div>
                        </td>
                        <td>
                          {units.length > 0 ? (
                            <div className="stack" style={{ gap: "0.25rem" }}>
                              {units.map((unit) => (
                                <div
                                  key={`${unit.sku}-${unit.attributeLabel}-${unit.priceSource}-${unit.spotDiscountPct ?? ""}-${unit.spotUnavailable}`}
                                  className="row"
                                  style={{ gap: "0.35rem", flexWrap: "wrap" }}
                                >
                                  <span className="mono" style={{ fontSize: "0.8rem" }}>
                                    <span className="tabular-nums">{unit.count}×</span> {unit.sku}
                                  </span>
                                  {unit.attributeLabel ? (
                                    <span className="muted" style={{ fontSize: "0.75rem" }}>
                                      ({unit.attributeLabel})
                                    </span>
                                  ) : null}
                                  <span
                                    className={unit.matched ? "tag" : "tag tag--warn"}
                                    style={{ fontSize: "0.7rem" }}
                                  >
                                    {describePriceSource(unit.priceSource, target.fallbackRegion)}
                                  </span>
                                  {describeSpotPricing(unit) ? (
                                    <span
                                      className={unit.spotUnavailable ? "tag tag--warn" : "tag"}
                                      style={{ fontSize: "0.7rem" }}
                                    >
                                      {describeSpotPricing(unit)}
                                    </span>
                                  ) : null}
                                </div>
                              ))}
                            </div>
                          ) : (
                            <span className="muted" style={{ fontSize: "0.8rem" }}>
                              {target.note || "No billable units"}
                            </span>
                          )}
                        </td>
                        <td className="tabular-nums">
                          {target.hourlySavingsUSD > 0 ? (
                            formatHourlyUSD(target.hourlySavingsUSD)
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </td>
                        <td className="tabular-nums">
                          {target.projectedMonthlyUSD > 0 ? (
                            formatMonthlyUSD(target.projectedMonthlyUSD)
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : null}

          <div
            className="row"
            style={{
              justifyContent: "space-between",
              flexWrap: "wrap",
              gap: "0.5rem",
              fontSize: "0.78rem",
            }}
          >
            <span className="muted">
              Best-effort estimate. On-demand prices come from the AWS Price List; Spot capacity
              uses the AWS Spot Instance Advisor average discount where available, otherwise the
              on-demand price is shown as an upper bound. Excludes storage, snapshots, and
              RI/Savings Plan discounts (
              {data.rateCardVersion ? `rate card ${data.rateCardVersion}, ` : ""}default{" "}
              {data.defaultRegion}).
            </span>
            {data.capturedAt ? (
              <span className="row muted" style={{ gap: "0.35rem" }}>
                <span>Snapshot captured</span>
                <TimezoneTimestamp iso={data.capturedAt} planTimezone={planTimezone} inline />
              </span>
            ) : null}
          </div>
        </div>
      ) : null}
    </section>
  );
}

export interface CostProjectionPanelProps {
  namespace: string;
  name: string;
  planTimezone: string;
  refreshKey?: number;
}

export function CostProjectionPanel({
  namespace,
  name,
  planTimezone,
  refreshKey = 0,
}: CostProjectionPanelProps) {
  const [selectedRegion, setSelectedRegion] = useState<string>("");
  const [data, setData] = useState<PlanCostProjection | null>(null);
  const [loading, setLoading] = useState<boolean>(true);
  const [refreshing, setRefreshing] = useState<boolean>(false);
  const [error, setError] = useState<ParsedApiError | null>(null);

  const beginRequest = useLatestRequest();
  const dataRef = useRef<PlanCostProjection | null>(null);
  useEffect(() => {
    dataRef.current = data;
  }, [data]);

  const loadProjection = useCallback(
    async (region: string, background: boolean) => {
      const signal = beginRequest();
      if (background && dataRef.current) {
        setRefreshing(true);
      } else {
        setLoading(true);
        setError(null);
      }

      try {
        const client = createBrowserApiClient();
        const { data: body, error: apiErr, response } = await client.GET(
          "/api/v1/plans/{namespace}/{name}/cost-projection",
          {
            params: {
              path: { namespace, name },
              query: region ? { region } : undefined,
            },
            signal,
          },
        );
        if (signal.aborted) {
          return;
        }
        if (apiErr || !body) {
          setError(parseApiError(apiErr, response.status));
          return;
        }
        setData(body);
        setError(null);
      } catch {
        if (signal.aborted) {
          return;
        }
        setError({
          status: 500,
          code: "network_error",
          message: "Unable to load cost projection from the API server.",
        });
      } finally {
        if (!signal.aborted) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [beginRequest, name, namespace],
  );

  useEffect(() => {
    void loadProjection(selectedRegion, refreshKey > 0);
  }, [loadProjection, refreshKey, selectedRegion]);

  return (
    <CostProjectionView
      planTimezone={planTimezone}
      loading={loading}
      refreshing={refreshing}
      data={data}
      error={error}
      selectedRegion={selectedRegion}
      onRegionChange={setSelectedRegion}
      onRetry={() => void loadProjection(selectedRegion, false)}
    />
  );
}
