import type {
  CostDataFreshness,
  CostPriceSource,
  CostTargetStatus,
  CostUnitEstimate,
  TargetCostProjection,
} from "@/lib/api/types";

const CURRENCY_WHOLE = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  maximumFractionDigits: 0,
});

const CURRENCY_STANDARD = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  minimumFractionDigits: 2,
  maximumFractionDigits: 2,
});

const CURRENCY_FINE = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  minimumFractionDigits: 4,
  maximumFractionDigits: 4,
});

export function formatUSD(amount: number): string {
  if (!Number.isFinite(amount) || amount <= 0) {
    return "$0.00";
  }
  if (amount >= 1000) {
    return CURRENCY_WHOLE.format(amount);
  }
  if (amount < 0.01) {
    return CURRENCY_FINE.format(amount);
  }
  return CURRENCY_STANDARD.format(amount);
}

export function formatHourlyUSD(amount: number): string {
  if (!Number.isFinite(amount) || amount <= 0) {
    return "$0.00/hr";
  }
  if (amount < 0.1) {
    return `~${CURRENCY_FINE.format(amount)}/hr`;
  }
  return `~${CURRENCY_STANDARD.format(amount)}/hr`;
}

export function formatMonthlyUSD(amount: number): string {
  if (!Number.isFinite(amount) || amount <= 0) {
    return "$0/mo";
  }
  if (amount >= 100) {
    return `~${CURRENCY_WHOLE.format(amount)}/mo`;
  }
  return `~${CURRENCY_STANDARD.format(amount)}/mo`;
}

export function formatHours(hours: number): string {
  if (!Number.isFinite(hours) || hours <= 0) {
    return "0h";
  }
  const rounded = Math.round(hours * 10) / 10;
  return `${Number.isInteger(rounded) ? rounded.toFixed(0) : rounded.toFixed(1)}h`;
}

export function describeFreshness(freshness: CostDataFreshness): string {
  switch (freshness) {
    case "live":
      return "Live hibernation snapshot";
    case "last_captured":
      return "Last captured snapshot";
    case "none":
    default:
      return "Awaiting first hibernation";
  }
}

export function describePriceSource(source: CostPriceSource, fallbackRegion?: string): string {
  switch (source) {
    case "exact-region":
      return "Exact region rate";
    case "region-multiplier":
      return "Regional multiplier";
    case "default-region-fallback":
      return `Fallback (${fallbackRegion || "us-east-1"})`;
    case "unknown":
    default:
      return "Not in rate card";
  }
}

export function describeTargetCostStatus(status: CostTargetStatus): {
  label: string;
  tagClass: string;
} {
  switch (status) {
    case "estimated":
      return { label: "Estimated", tagClass: "tag tag--ok" };
    case "partial":
      return { label: "Partial", tagClass: "tag tag--warn" };
    case "no_data":
      return { label: "No snapshot", tagClass: "tag" };
    case "unsupported":
    default:
      return { label: "Not estimable", tagClass: "tag" };
  }
}

export function formatUnitAttributes(attrs?: Record<string, string>): string {
  if (!attrs) {
    return "";
  }
  const parts: string[] = [];
  if (attrs.engine) {
    parts.push(attrs.engine);
  }
  if (attrs.multiAZ === "true") {
    parts.push("Multi-AZ");
  }
  if (attrs.os && attrs.os.toLowerCase() !== "linux") {
    parts.push(attrs.os.charAt(0).toUpperCase() + attrs.os.slice(1));
  }
  if (attrs.capacityType && attrs.capacityType.toLowerCase() === "spot") {
    parts.push("Spot");
  }
  return parts.join(" · ");
}

export interface AggregatedCostUnit {
  sku: string;
  count: number;
  attributeLabel: string;
  priceSource: CostPriceSource;
  matched: boolean;
}

/**
 * Collapses per-resource cost units into one row per distinct
 * SKU + attributes + price source, summing quantities. First-seen order is kept.
 */
export function aggregateCostUnits(units: CostUnitEstimate[]): AggregatedCostUnit[] {
  const groups = new Map<string, AggregatedCostUnit>();
  for (const unit of units) {
    const attributeLabel = formatUnitAttributes(unit.attributes);
    const key = [unit.sku, attributeLabel, unit.priceSource, unit.matched].join("\u0000");
    const count = Math.max(unit.quantity, 1);
    const existing = groups.get(key);
    if (existing) {
      existing.count += count;
    } else {
      groups.set(key, {
        sku: unit.sku,
        count,
        attributeLabel,
        priceSource: unit.priceSource,
        matched: unit.matched,
      });
    }
  }
  return Array.from(groups.values());
}

/** Renders a target's connector as "namespace/name" (kind is shown separately). */
export function formatConnectorRef(
  connector: NonNullable<TargetCostProjection["connector"]>,
): string {
  return connector.namespace ? `${connector.namespace}/${connector.name}` : connector.name;
}
