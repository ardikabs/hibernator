import type { ApiClient } from "@/lib/api/client";
import type {
  Connector,
  ConnectorStatus,
  ConnectorKind,
  ConnectorSummary,
  ExecutorAccess,
} from "@/lib/api/types";

export type ConnectorReadyFilter = "" | "ready" | "notReady";

export interface ConnectorFilters {
  search: string;
  namespace: string;
  kind: ConnectorKind | "";
  ready: ConnectorReadyFilter;
}

export const DEFAULT_CONNECTOR_FILTERS: ConnectorFilters = {
  search: "",
  namespace: "",
  kind: "",
  ready: "",
};

export function hasActiveConnectorFilters(filters: ConnectorFilters): boolean {
  return (
    filters.search.trim() !== "" || filters.namespace !== "" || filters.kind !== "" || filters.ready !== ""
  );
}

const TYPE_LABELS: Record<string, string> = {
  aws: "AWS",
  eks: "EKS",
  gke: "GKE",
  k8s: "Kubernetes",
};

export function connectorTypeLabel(connector: Pick<ConnectorSummary, "kind" | "providerType" | "clusterType">): string {
  const raw = connector.kind === "CloudProvider" ? connector.providerType : connector.clusterType;
  if (!raw) {
    return "Unknown";
  }
  return TYPE_LABELS[raw] ?? raw;
}

export function filterConnectors(items: readonly ConnectorSummary[], filters: ConnectorFilters): ConnectorSummary[] {
  const needle = filters.search.trim().toLowerCase();
  return items.filter((item) => {
    if (filters.namespace && item.namespace !== filters.namespace) {
      return false;
    }
    if (filters.kind && item.kind !== filters.kind) {
      return false;
    }
    if (filters.ready === "ready" && !item.ready) {
      return false;
    }
    if (filters.ready === "notReady" && item.ready) {
      return false;
    }
    if (!needle) {
      return true;
    }
    const haystack = [
      item.name,
      item.namespace,
      item.kind,
      connectorTypeLabel(item),
      item.message ?? "",
    ]
      .join(" ")
      .toLowerCase();
    return haystack.includes(needle);
  });
}

export function extractConnectorNamespaces(items: readonly ConnectorSummary[]): string[] {
  return [...new Set(items.map((item) => item.namespace))].sort();
}

export function connectorHref(kind: ConnectorKind, namespace: string, name: string): string {
  return `/connectors/${encodeURIComponent(kind)}/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`;
}

export interface ExecutorAccessSummary {
  allowed: number;
  total: number;
  label: string;
}

export function summarizeExecutorAccess(access: readonly ExecutorAccess[] | undefined): ExecutorAccessSummary {
  const total = access?.length ?? 0;
  if (total === 0) {
    return { allowed: 0, total: 0, label: "Not probed" };
  }
  const allowed = access!.filter((a) => a.allowed).length;
  return { allowed, total, label: `${allowed} of ${total} executor${total === 1 ? "" : "s"} allowed` };
}

// connectorUsageCount totals the references, or returns undefined when the API could not
// determine usage. Unknown is not zero: callers must not treat it as unused.
export function connectorUsageCount(connector: Pick<Connector, "usage">): number | undefined {
  if (!connector.usage) {
    return undefined;
  }
  return connector.usage.references.length + connector.usage.hiddenCount;
}

export function connectorUsedByLabel(count: number | undefined): string {
  if (count === undefined) {
    return "Usage unavailable";
  }
  if (count === 0) {
    return "Unused";
  }
  return `${count} ${count === 1 ? "reference" : "references"}`;
}

// deleteBlockedReason explains why Delete is disabled, or returns undefined when the API
// would accept it. The API re-checks, so a plan that starts using the connector after the
// page loaded still gets a 409. With usage unknown the API refuses the delete anyway, so the
// button stays off rather than implying the connector is safe to remove.
export function deleteBlockedReason(connector: Connector): string | undefined {
  if (!connector.ownership.editable) {
    return connector.ownership.reason || "This connector is managed outside the console.";
  }
  const count = connectorUsageCount(connector);
  if (count === undefined) {
    return "Usage unavailable: the server could not check what references this connector. Reload to try again.";
  }
  if (count === 0) {
    return undefined;
  }
  return count === 1
    ? "Used by 1 object. Remove its reference to this connector first."
    : `Used by ${count} objects. Remove their references to this connector first.`;
}

// statusBoardSetupStep picks what an empty status board asks for: a connector until a usable
// one exists, then a plan. With no plans, the controller skips every connector (NotInUse)
// unless probeUnreferenced is on, so a skipped connector counts as usable: it is probed as
// soon as the first plan uses it.
export function statusBoardSetupStep(connectors: readonly ConnectorSummary[]): "connector" | "plan" {
  return connectors.some((c) => c.ready || c.readyReason === "NotInUse") ? "plan" : "connector";
}

export interface ConnectorReadyBadge {
  status: "Ready" | "Error" | "Pending";
  label: string;
}

// connectorReadyBadge tells "probed and failing" apart from "not probed": the controller
// skips connectors no active plan uses (reason NotInUse), so those are not failures.
export function connectorReadyBadge(
  connector: Pick<ConnectorStatus, "ready" | "lastProbeTime" | "lastValidated"> & { readyReason?: string },
): ConnectorReadyBadge {
  if (connector.ready) {
    return { status: "Ready", label: "Ready" };
  }
  if (connector.readyReason === "NotInUse") {
    return { status: "Pending", label: "Not in use" };
  }
  if (!connector.lastProbeTime && !connector.lastValidated) {
    return { status: "Pending", label: "Not probed" };
  }
  return { status: "Error", label: "Not ready" };
}

// readyConditionReason finds the Ready condition's reason on a detail response.
export function readyConditionReason(status: ConnectorStatus): string | undefined {
  return status.conditions?.find((c) => c.type === "Ready")?.reason;
}

export interface FetchAllConnectorsQuery {
  namespace?: string;
  kind?: ConnectorKind;
  ready?: boolean;
  search?: string;
}

export interface FetchAllConnectorsResult {
  items: ConnectorSummary[];
  error?: unknown;
  status: number;
}

const MAX_CONNECTOR_PAGE_LIMIT = 500;

// fetchAllConnectors loads every connector matching query by walking 500-item pages,
// so form dropdowns and pickers continue to list all connectors past the default page size.
export async function fetchAllConnectors(
  client: ApiClient,
  query: FetchAllConnectorsQuery = {},
  signal?: AbortSignal,
): Promise<FetchAllConnectorsResult> {
  const all: ConnectorSummary[] = [];
  let offset = 0;

  while (true) {
    const { data, error, response } = await client.GET("/api/v1/connectors", {
      params: {
        query: {
          ...query,
          limit: MAX_CONNECTOR_PAGE_LIMIT,
          offset,
        },
      },
      signal,
    });
    if (error || !data) {
      return { items: all, error, status: response.status };
    }
    all.push(...data.items);
    if (!data.pagination?.hasMore || data.items.length === 0) {
      return { items: all, status: response.status };
    }
    offset += data.items.length;
  }
}
