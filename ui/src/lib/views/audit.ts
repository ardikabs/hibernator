import type {
  AuditEntry,
  AuditExportFormat,
  AuditOutcome,
  AuditQueryParams,
  AuditResourceKind,
  AuditSource,
  AuditStoreMeta,
  CurrentUserResponse,
} from "@/lib/api/types";
import { withBasePath } from "@/lib/base-path";

export type AuditTimeRange = "24h" | "7d" | "30d" | "all";

export interface AuditFilters {
  search: string;
  source: AuditSource | "";
  outcome: AuditOutcome | "";
  resourceKind: AuditResourceKind | "";
  namespace: string;
  range: AuditTimeRange;
}

export const DEFAULT_AUDIT_FILTERS: AuditFilters = {
  search: "",
  source: "",
  outcome: "",
  resourceKind: "",
  namespace: "",
  range: "7d",
};

export const AUDIT_DEFAULT_PAGE_SIZE = 50 as const;

export const AUDIT_SOURCES: readonly AuditSource[] = ["api", "kubernetes"];

export const AUDIT_OUTCOMES: readonly AuditOutcome[] = ["allowed", "denied", "failed"];

export const AUDIT_RESOURCE_KINDS: readonly AuditResourceKind[] = [
  "HibernatePlan",
  "ScheduleException",
  "CloudProvider",
  "K8SCluster",
  "HibernateNotification",
];

export const AUDIT_TIME_RANGES: readonly { value: AuditTimeRange; label: string }[] = [
  { value: "24h", label: "Last 24h" },
  { value: "7d", label: "Last 7d" },
  { value: "30d", label: "Last 30d" },
  { value: "all", label: "All retained" },
];

const RANGE_DURATION_MS: Record<Exclude<AuditTimeRange, "all">, number> = {
  "24h": 24 * 60 * 60 * 1000,
  "7d": 7 * 24 * 60 * 60 * 1000,
  "30d": 30 * 24 * 60 * 60 * 1000,
};

/**
 * Returns true iff the signed-in user's /api/v1/me rules explicitly grant audit:get.
 * Returns false while loading (me == null) or for roles like role:readonly.
 */
export function canReadAudit(me: CurrentUserResponse | null | undefined): boolean {
  const rules = me?.permissions?.rules;
  if (!Array.isArray(rules)) {
    return false;
  }
  return rules.some((rule) => rule.resource === "audit" && rule.actions.includes("get"));
}

export function hasActiveAuditFilters(filters: AuditFilters): boolean {
  return (
    filters.search.trim() !== "" ||
    filters.source !== "" ||
    filters.outcome !== "" ||
    filters.resourceKind !== "" ||
    filters.namespace !== "" ||
    filters.range !== DEFAULT_AUDIT_FILTERS.range
  );
}

export function computeAuditFromIso(
  range: AuditTimeRange,
  now: Date = new Date(),
): string | undefined {
  if (range === "all") {
    return undefined;
  }
  const duration = RANGE_DURATION_MS[range];
  return new Date(now.getTime() - duration).toISOString();
}

export function buildAuditQueryParams(
  filters: AuditFilters,
  pagination: { limit: number; offset: number },
  now: Date = new Date(),
): AuditQueryParams {
  const query: AuditQueryParams = {
    limit: pagination.limit,
    offset: pagination.offset,
  };
  const search = filters.search.trim();
  if (search) {
    query.search = search;
  }
  if (filters.source) {
    query.source = filters.source;
  }
  if (filters.outcome) {
    query.outcome = filters.outcome;
  }
  if (filters.resourceKind) {
    query.resourceKind = filters.resourceKind;
  }
  if (filters.namespace) {
    query.namespace = filters.namespace;
  }
  const from = computeAuditFromIso(filters.range, now);
  if (from) {
    query.from = from;
  }
  return query;
}

export function buildAuditExportHref(
  filters: AuditFilters,
  format: AuditExportFormat,
  basePath: string = "",
  now: Date = new Date(),
): string {
  const params = new URLSearchParams();
  params.set("format", format);

  const search = filters.search.trim();
  if (search) {
    params.set("search", search);
  }
  if (filters.source) {
    params.set("source", filters.source);
  }
  if (filters.outcome) {
    params.set("outcome", filters.outcome);
  }
  if (filters.resourceKind) {
    params.set("resourceKind", filters.resourceKind);
  }
  if (filters.namespace) {
    params.set("namespace", filters.namespace);
  }
  const from = computeAuditFromIso(filters.range, now);
  if (from) {
    params.set("from", from);
  }

  return withBasePath(`/api/v1/audit/export?${params.toString()}`, basePath);
}

export function parseAuditDownloadFilename(
  contentDisposition: string | null,
  fallback: string,
): string {
  if (!contentDisposition) {
    return fallback;
  }
  const quotedMatch = /filename="([^"]+)"/i.exec(contentDisposition);
  const rawName = quotedMatch?.[1] ?? /filename=([^;\s]+)/i.exec(contentDisposition)?.[1];
  const cleaned = rawName?.trim().replace(/[/\\]/g, "");
  return cleaned || fallback;
}

export function isDeletedAuditEntry(entry: AuditEntry): boolean {
  if (entry.outcome !== "allowed") {
    return false;
  }
  const normalized = entry.action.trim().toLowerCase();
  return normalized === "delete" || normalized.endsWith(".delete");
}

function isUncreatedAuditEntry(entry: AuditEntry): boolean {
  if (entry.outcome === "allowed") {
    return false;
  }
  const normalized = entry.action.trim().toLowerCase();
  return normalized === "create" || normalized.endsWith(".create");
}

/**
 * Returns the UI detail route for an audited resource, or null when no valid destination exists
 * (deleted resources, denied/failed creates, HibernateNotification, or cluster-wide / missing
 * resource metadata).
 */
export function auditResourceHref(entry: AuditEntry): string | null {
  if (!entry.resourceKind || !entry.namespace || !entry.name) {
    return null;
  }
  if (isDeletedAuditEntry(entry) || isUncreatedAuditEntry(entry)) {
    return null;
  }
  switch (entry.resourceKind) {
    case "HibernatePlan":
      return `/plans/${encodeURIComponent(entry.namespace)}/${encodeURIComponent(entry.name)}`;
    case "CloudProvider":
    case "K8SCluster":
      return `/connectors/${encodeURIComponent(entry.resourceKind)}/${encodeURIComponent(entry.namespace)}/${encodeURIComponent(entry.name)}`;
    case "ScheduleException":
      return `/exceptions?namespace=${encodeURIComponent(entry.namespace)}&search=${encodeURIComponent(entry.name)}`;
    case "HibernateNotification":
    default:
      return null;
  }
}

export function auditOutcomeLabel(outcome: AuditOutcome): string {
  switch (outcome) {
    case "allowed":
      return "Allowed";
    case "denied":
      return "Denied";
    case "failed":
      return "Failed";
  }
}

export function auditOutcomeTone(outcome: AuditOutcome): AuditOutcome {
  return outcome;
}

export function auditSourceLabel(source: AuditSource): string {
  return source === "api" ? "Web UI" : "K8s API";
}

export function auditSourceFilterLabel(source: AuditSource): string {
  return source === "api" ? "Web Console / API" : "Kubernetes API";
}

export function formatAuditStoreSummary(store: AuditStoreMeta): string {
  const capacity = store.capacity.toLocaleString("en-US");
  if (store.backend === "valkey") {
    const retention = store.retentionDays > 0 ? ` (${store.retentionDays}d)` : "";
    return `Valkey · up to ${capacity} entries${retention}`;
  }
  return `In-memory · up to ${capacity} entries (single replica, resets on restart)`;
}

export function formatWebhookCaptureSummary(store: AuditStoreMeta): string {
  return store.webhookCaptureEnabled
    ? "K8s API capture active"
    : "K8s API capture off (webhook disabled)";
}
