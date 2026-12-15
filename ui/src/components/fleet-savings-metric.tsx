import type { FleetCostSummary } from "@/lib/api/types";
import { FLEET_PRICING_PARTIAL_HINT, formatMonthlyUSD } from "@/lib/views/cost";
import { InfoHint } from "./info-hint";

/**
 * Status Board "Est. monthly savings" KPI. While no plan is priced it shows the
 * same muted placeholder as for plans awaiting snapshots instead of "$0", and
 * says why when the cause is region pricing data still loading.
 */
export function FleetSavingsMetric({ cost }: { cost: FleetCostSummary }) {
  const priced = cost.estimatedPlans > 0;
  return (
    <div className="summary-metric">
      <div className="summary-metric__label summary-metric__label--hinted">
        <span>Est. monthly savings</span>
        <InfoHint label="estimated monthly savings">
          Compute cost avoided per month, summed across plans. Per plan: the hourly price of what
          was running at its last hibernation, × scheduled off-hours per week, × 30/7. Only the
          base schedule counts; exceptions are not reflected. On-demand prices come from the AWS
          Price List; Spot capacity uses the AWS Spot Instance Advisor average discount (data as
          published by AWS; it may lag), and falls back to the on-demand price as an upper bound
          when no entry exists. Excludes storage, snapshots and RI/Savings Plan discounts.
          Best-effort estimate. Plans without a captured snapshot are left out.
          {cost.pricingPartial ? ` ${FLEET_PRICING_PARTIAL_HINT}` : ""}
        </InfoHint>
      </div>
      <div className="summary-metric__value tabular-nums">
        {priced ? formatMonthlyUSD(cost.projectedMonthlyUSD) : "—"}
      </div>
      <div className="field__hint" style={{ marginTop: "0.15rem" }}>
        {priced
          ? `${cost.estimatedPlans}/${cost.totalPlans} plans estimable`
          : cost.pricingPartial
            ? "Awaiting pricing data"
            : "Awaiting snapshots"}
      </div>
    </div>
  );
}
