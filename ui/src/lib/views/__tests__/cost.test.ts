import { describe, expect, it } from "vitest";
import {
  aggregateCostUnits,
  describeFreshness,
  describePricingNotices,
  describePriceSource,
  formatConnectorRef,
  describeTargetCostStatus,
  formatHourlyUSD,
  formatHours,
  formatMonthlyUSD,
  formatUnitAttributes,
  formatUSD,
} from "../cost";

describe("cost view helpers", () => {
  it("formats USD amounts across magnitudes", () => {
    expect(formatUSD(0)).toBe("$0.00");
    expect(formatUSD(0.0052)).toBe("$0.0052");
    expect(formatUSD(42.5)).toBe("$42.50");
    expect(formatUSD(1240.4)).toBe("$1,240");
  });

  it("formats hourly and monthly figures", () => {
    expect(formatHourlyUSD(0.0416)).toBe("~$0.0416/hr");
    expect(formatHourlyUSD(0.7464)).toBe("~$0.75/hr");
    expect(formatMonthlyUSD(18.5)).toBe("~$18.50/mo");
    expect(formatMonthlyUSD(313.49)).toBe("~$313/mo");
    expect(formatMonthlyUSD(0)).toBe("$0/mo");
  });

  it("formats hours and attributes cleanly", () => {
    expect(formatHours(98)).toBe("98h");
    expect(formatHours(2.25)).toBe("2.3h");
    expect(formatUnitAttributes({ engine: "postgres", multiAZ: "true" })).toBe("postgres · Multi-AZ");
    expect(formatUnitAttributes({ os: "linux" })).toBe("");
    expect(formatUnitAttributes({ os: "windows" })).toBe("Windows");
    expect(formatUnitAttributes({ os: "linux", capacityType: "spot" })).toBe("Spot");
    expect(formatUnitAttributes({ os: "windows", capacityType: "spot" })).toBe("Windows · Spot");
    expect(formatUnitAttributes({ os: "linux", capacityType: "on-demand" })).toBe("");
  });

  it("describes freshness, price source, and target statuses", () => {
    expect(describeFreshness("live")).toBe("Live hibernation snapshot");
    expect(describeFreshness("last_captured")).toBe("Last captured snapshot");
    expect(describeFreshness("none")).toBe("Awaiting first hibernation");
    expect(describePriceSource("exact-region")).toBe("Exact region rate");
    expect(describePriceSource("default-region-fallback", "us-east-1")).toBe("Fallback (us-east-1)");
    expect(describeTargetCostStatus("estimated").label).toBe("Estimated");
    expect(describeTargetCostStatus("unsupported").label).toBe("Not estimable");
  });

  it("aggregates duplicate cost units by SKU, attributes, and price source", () => {
    const unit = (resourceKey: string, sku: string, quantity = 1, attributes?: Record<string, string>) => ({
      resourceKey,
      service: "rds",
      sku,
      quantity,
      unitHourlyUSD: 0.1,
      totalHourlyUSD: 0.1 * quantity,
      priceSource: "exact-region" as const,
      matched: true,
      attributes,
    });
    const result = aggregateCostUnits([
      unit("a", "db.t4g.medium"),
      unit("b", "db.t4g.small"),
      unit("c", "db.t4g.medium"),
      unit("d", "db.t4g.small"),
      unit("e", "db.t4g.large", 3),
      unit("f", "db.t4g.large", 1, { multiAZ: "true" }),
    ]);
    expect(result.map((r) => [r.sku, r.count, r.attributeLabel])).toEqual([
      ["db.t4g.medium", 2, ""],
      ["db.t4g.small", 2, ""],
      ["db.t4g.large", 3, ""],
      ["db.t4g.large", 1, "Multi-AZ"],
    ]);
    expect(aggregateCostUnits([])).toEqual([]);
  });

  it("does not merge units that differ in spot discount or spot availability", () => {
    const unit = (resourceKey: string, extra: { spotDiscountPct?: number; spotUnavailable?: boolean }) => ({
      resourceKey,
      service: "ec2",
      sku: "m6i.large",
      quantity: 1,
      unitHourlyUSD: 0.04,
      totalHourlyUSD: 0.04,
      priceSource: "exact-region" as const,
      matched: true,
      attributes: { os: "linux", capacityType: "spot" },
      ...extra,
    });
    const result = aggregateCostUnits([
      unit("a", { spotDiscountPct: 59 }),
      unit("b", { spotDiscountPct: 59 }),
      unit("c", { spotDiscountPct: 40 }),
      unit("d", { spotUnavailable: true }),
      unit("e", {}),
    ]);
    expect(result.map((r) => [r.count, r.spotDiscountPct, r.spotUnavailable])).toEqual([
      [2, 59, false],
      [1, 40, false],
      [1, undefined, true],
      [1, undefined, false],
    ]);
  });

  it("formats connector references", () => {
    expect(formatConnectorRef({ kind: "CloudProvider", name: "aws-prod", namespace: "team-a" })).toBe(
      "team-a/aws-prod",
    );
    expect(formatConnectorRef({ kind: "K8SCluster", name: "eks" })).toBe("eks");
  });

  describe("describePricingNotices", () => {
    it("says nothing when pricing data is ready", () => {
      expect(describePricingNotices({ status: "ready" }, 2)).toEqual([]);
    });

    it("names the loading regions and the fallback region", () => {
      expect(
        describePricingNotices(
          { status: "loading", loadingRegions: ["eu-west-1", "ap-southeast-1"], fallbackRegion: "us-east-1" },
          1,
        ),
      ).toEqual(["Pricing data for eu-west-1, ap-southeast-1 is still loading \u2014 showing us-east-1 prices."]);
    });

    it("lists unavailable regions before loading ones when both are present", () => {
      expect(
        describePricingNotices(
          {
            status: "unavailable",
            loadingRegions: ["eu-west-1"],
            unavailableRegions: ["ap-southeast-1"],
            fallbackRegion: "us-east-1",
          },
          1,
        ),
      ).toEqual([
        "Pricing data for ap-southeast-1 is unavailable \u2014 showing us-east-1 prices.",
        "Pricing data for eu-west-1 is still loading \u2014 showing us-east-1 prices.",
      ]);
    });

    it("drops the fallback clause when no region stands in", () => {
      expect(
        describePricingNotices({ status: "loading", loadingRegions: ["eu-west-1"] }, 1),
      ).toEqual(["Pricing data for eu-west-1 is still loading."]);
      expect(
        describePricingNotices({ status: "unavailable", unavailableRegions: ["eu-west-1"] }, 1),
      ).toEqual(["Pricing data for eu-west-1 is unavailable."]);
    });

    it("gives one no-estimate notice when nothing is priced yet", () => {
      expect(
        describePricingNotices({ status: "loading", loadingRegions: ["eu-west-1"] }, 0),
      ).toEqual(["Pricing data is loading. No estimate yet."]);
      expect(
        describePricingNotices(
          { status: "unavailable", unavailableRegions: ["eu-west-1"], loadingRegions: ["us-east-1"] },
          0,
        ),
      ).toEqual(["Pricing data is unavailable. No estimate yet."]);
    });
  });
});
