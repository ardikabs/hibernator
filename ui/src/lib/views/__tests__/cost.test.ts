import { describe, expect, it } from "vitest";
import {
  describeFreshness,
  describePriceSource,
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
});
