import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { PlanCostProjection } from "@/lib/api/types";
import { CostProjectionView } from "../cost-projection-panel";

const sampleProjection: PlanCostProjection = {
  currency: "USD",
  rateCardVersion: "2026-12",
  defaultRegion: "us-east-1",
  supportedRegions: ["ap-southeast-1", "eu-west-1", "us-east-1"],
  hourlySavingsUSD: 0.7464,
  projectedWeeklyUSD: 73.15,
  projectedMonthlyUSD: 313.49,
  scheduledOffHoursPerWeek: 98,
  currentCycle: {
    hibernatedSince: "2026-12-11T20:00:00Z",
    nextWakeUpAt: "2026-12-14T06:00:00Z",
    elapsedHours: 2,
    savedSoFarUSD: 1.49,
    projectedCycleHours: 58,
    projectedCycleUSD: 43.29,
  },
  estimatedTargets: 2,
  totalTargets: 3,
  dataFreshness: "live",
  capturedAt: "2026-12-11T20:00:00Z",
  targets: [
    {
      target: "app-ec2",
      executor: "ec2",
      status: "estimated",
      region: "ap-southeast-1",
      connector: { kind: "CloudProvider", name: "aws-prod", namespace: "team-a" },
      hourlySavingsUSD: 0.2304,
      projectedWeeklyUSD: 22.58,
      projectedMonthlyUSD: 96.77,
      units: [
        {
          resourceKey: "i-1",
          service: "ec2",
          sku: "m6i.large",
          quantity: 1,
          unitHourlyUSD: 0.1152,
          totalHourlyUSD: 0.1152,
          priceSource: "region-multiplier",
          matched: true,
          attributes: { os: "linux" },
        },
      ],
    },
    {
      target: "app-rds",
      executor: "rds",
      status: "estimated",
      region: "ap-southeast-1",
      hourlySavingsUSD: 0.516,
      projectedWeeklyUSD: 50.57,
      projectedMonthlyUSD: 216.72,
      units: [
        {
          resourceKey: "instance:db",
          service: "rds",
          sku: "db.r6g.large",
          quantity: 1,
          unitHourlyUSD: 0.516,
          totalHourlyUSD: 0.516,
          priceSource: "region-multiplier",
          matched: true,
          attributes: { engine: "postgres", multiAZ: "true" },
        },
      ],
    },
    {
      target: "karpenter-nodes",
      executor: "karpenter",
      status: "unsupported",
      hourlySavingsUSD: 0,
      projectedWeeklyUSD: 0,
      projectedMonthlyUSD: 0,
      note: 'executor "karpenter" does not expose billable compute parameters',
    },
  ],
};

describe("CostProjectionView", () => {
  it("explains every headline metric with an info hint", () => {
    const html = renderToStaticMarkup(
      <CostProjectionView
        planTimezone="UTC"
        loading={false}
        data={sampleProjection}
        error={null}
        selectedRegion=""
        onRegionChange={() => {}}
      />,
    );

    for (const label of [
      "estimated hourly savings",
      "projected weekly savings",
      "projected monthly savings",
      "saved this cycle",
      "projected savings until wakeup",
    ]) {
      expect(html).toContain(`aria-label="About ${label}"`);
    }
    expect(html).toContain("30-day month");
  });

  it("renders headline metrics, live cycle progress, SKU breakdown, and unsupported targets", () => {
    const html = renderToStaticMarkup(
      <CostProjectionView
        planTimezone="UTC"
        loading={false}
        data={sampleProjection}
        error={null}
        selectedRegion=""
        onRegionChange={() => {}}
      />,
    );

    expect(html).toContain("Estimated Savings Opportunity");
    expect(html).toContain("Live hibernation snapshot");
    expect(html).toContain("2 of 3 targets estimable");
    expect(html).toContain("~$0.75/hr");
    expect(html).toContain("~$313/mo");
    expect(html).toContain("Saved this cycle");
    expect(html).toContain("Projected until wakeup");
    expect(html).toContain("m6i.large");
    expect(html).toContain("db.r6g.large");
    expect(html).toContain("postgres · Multi-AZ");
    expect(html).toContain("Not estimable");
    expect(html).toContain("ap-southeast-1");
    expect(html).toContain("via CloudProvider team-a/aws-prod");
    expect(html).toContain("Auto · per target connector region");
    expect(html).not.toContain("Connector default");
  });

  it("renders awaiting snapshot state when no restore data exists", () => {
    const html = renderToStaticMarkup(
      <CostProjectionView
        planTimezone="UTC"
        loading={false}
        data={{
          ...sampleProjection,
          hourlySavingsUSD: 0,
          projectedWeeklyUSD: 0,
          projectedMonthlyUSD: 0,
          currentCycle: undefined,
          estimatedTargets: 0,
          dataFreshness: "none",
          targets: [
            {
              target: "app-ec2",
              executor: "ec2",
              status: "no_data",
              region: "us-east-1",
              hourlySavingsUSD: 0,
              projectedWeeklyUSD: 0,
              projectedMonthlyUSD: 0,
              note: "awaiting first hibernation restore snapshot",
            },
          ],
        }}
        error={null}
        selectedRegion=""
        onRegionChange={() => {}}
      />,
    );

    expect(html).toContain("Awaiting first hibernation");
    expect(html).toContain("No snapshot");
    expect(html).toContain("awaiting first hibernation restore snapshot");
  });
});
