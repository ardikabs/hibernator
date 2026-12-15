import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { FleetCostSummary } from "@/lib/api/types";
import { FleetSavingsMetric } from "../fleet-savings-metric";

const PARTIAL_SENTENCE = "Some plans use fallback region prices because their region is not in the loaded cost model.";

const fleet: FleetCostSummary = {
  currency: "USD",
  hourlySavingsUSD: 1.2,
  projectedMonthlyUSD: 310.5,
  estimatedPlans: 3,
  totalPlans: 4,
  defaultRegion: "us-east-1",
};

describe("FleetSavingsMetric", () => {
  it("shows the monthly figure and no fallback sentence when pricing is complete", () => {
    const html = renderToStaticMarkup(<FleetSavingsMetric cost={fleet} />);

    expect(html).toContain("~$311/mo");
    expect(html).toContain("3/4 plans estimable");
    expect(html).not.toContain(PARTIAL_SENTENCE);
  });

  it("adds the fallback sentence to the hint only when pricing is partial", () => {
    const html = renderToStaticMarkup(<FleetSavingsMetric cost={{ ...fleet, pricingPartial: true }} />);

    expect(html).toContain(PARTIAL_SENTENCE);
    expect(html).toContain("~$311/mo");
  });

  it("shows a muted placeholder instead of $0 while nothing is priced", () => {
    const html = renderToStaticMarkup(
      <FleetSavingsMetric
        cost={{ ...fleet, estimatedPlans: 0, hourlySavingsUSD: 0, projectedMonthlyUSD: 0, pricingPartial: true }}
      />,
    );

    expect(html).toContain("—");
    expect(html).toContain("Pricing data unavailable");
    expect(html).not.toMatch(/\$0/);
    expect(html).toContain(PARTIAL_SENTENCE);
  });

  it("keeps the existing placeholder wording when plans only await snapshots", () => {
    const html = renderToStaticMarkup(
      <FleetSavingsMetric cost={{ ...fleet, estimatedPlans: 0, hourlySavingsUSD: 0, projectedMonthlyUSD: 0 }} />,
    );

    expect(html).toContain("Awaiting snapshots");
    expect(html).not.toContain(PARTIAL_SENTENCE);
  });
});
