import type { FleetSummary, PlanPhase, StatusBoardItem } from "@/lib/api/types";

export interface StatusBoardFilters {
  search: string;
  namespace: string;
  team: string;
  env: string;
  connector: string;
  executor: string;
  phase: PlanPhase | "";
  availableNowOnly: boolean;
}

export type StatusBoardGroupBy = "none" | "namespace" | "team" | "env" | "phase";

export const DEFAULT_STATUS_BOARD_FILTERS: StatusBoardFilters = {
  search: "",
  namespace: "",
  team: "",
  env: "",
  connector: "",
  executor: "",
  phase: "",
  availableNowOnly: false,
};

export interface StatusBoardFacets {
  namespaces: string[];
  teams: string[];
  envs: string[];
  connectors: string[];
  executors: string[];
  phases: PlanPhase[];
}

export interface StatusBoardGroup {
  key: string;
  label: string;
  items: StatusBoardItem[];
}

// app.kubernetes.io/part-of is deliberately absent: D11 stamps it with "hibernator"
// on every plan, so it would put every unlabeled plan on a "hibernator" team.
// Mirrors planTeam in internal/api/server/status_board.go.
const TEAM_LABEL_KEYS = ["hibernator.ardikabs.com/team", "team"] as const;

export function getTeamLabel(item: StatusBoardItem): string {
  const labels = item.labels ?? {};
  for (const key of TEAM_LABEL_KEYS) {
    const value = labels[key]?.trim();
    if (value) {
      return value;
    }
  }
  return "";
}

export function getEnvLabel(item: StatusBoardItem): string {
  const labels = item.labels ?? {};
  return (
    labels["hibernator.ardikabs.com/env"] ??
    labels["env"] ??
    labels["environment"] ??
    ""
  ).trim();
}

export function extractStatusBoardFacets(items: StatusBoardItem[]): StatusBoardFacets {
  const namespaces = new Set<string>();
  const teams = new Set<string>();
  const envs = new Set<string>();
  const connectors = new Set<string>();
  const executors = new Set<string>();
  const phases = new Set<PlanPhase>();

  for (const item of items) {
    if (item.namespace) {
      namespaces.add(item.namespace);
    }
    const team = getTeamLabel(item);
    if (team) {
      teams.add(team);
    }
    const env = getEnvLabel(item);
    if (env) {
      envs.add(env);
    }
    phases.add(item.phase);

    for (const target of item.targets) {
      if (target.executor) {
        executors.add(target.executor);
      }
      if (target.connector?.name) {
        connectors.add(target.connector.name);
      }
    }
  }

  return {
    namespaces: Array.from(namespaces).sort(),
    teams: Array.from(teams).sort(),
    envs: Array.from(envs).sort(),
    connectors: Array.from(connectors).sort(),
    executors: Array.from(executors).sort(),
    phases: Array.from(phases).sort() as PlanPhase[],
  };
}

export function hasActiveStatusBoardFilters(filters: StatusBoardFilters): boolean {
  return Boolean(
    filters.search.trim() ||
      filters.namespace ||
      filters.team ||
      filters.env ||
      filters.connector ||
      filters.executor ||
      filters.phase ||
      filters.availableNowOnly,
  );
}

export function filterStatusBoardItems(
  items: StatusBoardItem[],
  filters: StatusBoardFilters,
): StatusBoardItem[] {
  const query = filters.search.trim().toLowerCase();

  return items.filter((item) => {
    if (filters.availableNowOnly && !item.availableNow) {
      return false;
    }
    if (filters.namespace && item.namespace !== filters.namespace) {
      return false;
    }
    if (filters.team && getTeamLabel(item) !== filters.team) {
      return false;
    }
    if (filters.env && getEnvLabel(item) !== filters.env) {
      return false;
    }
    if (filters.phase && item.phase !== filters.phase) {
      return false;
    }
    if (
      filters.connector &&
      !item.targets.some((target) => target.connector?.name === filters.connector)
    ) {
      return false;
    }
    if (
      filters.executor &&
      !item.targets.some((target) => target.executor === filters.executor)
    ) {
      return false;
    }

    if (query) {
      const haystacks: string[] = [
        item.name,
        item.namespace,
        item.phase,
        item.cause,
        item.reason ?? "",
        item.timezone,
        getTeamLabel(item),
        getEnvLabel(item),
        item.ownership.reference ?? "",
        ...item.targets.flatMap((t) => [t.name, t.executor, t.connector?.name ?? ""]),
        ...(item.activeExceptions ?? []).map((exc) => exc.name),
      ];
      const matches = haystacks.some((value) => value.toLowerCase().includes(query));
      if (!matches) {
        return false;
      }
    }

    return true;
  });
}

export function groupStatusBoardItems(
  items: StatusBoardItem[],
  groupBy: StatusBoardGroupBy,
): StatusBoardGroup[] {
  if (groupBy === "none") {
    return [{ key: "all", label: "All plans", items }];
  }

  const map = new Map<string, StatusBoardItem[]>();

  for (const item of items) {
    let key = "";
    if (groupBy === "namespace") {
      key = item.namespace || "Unassigned";
    } else if (groupBy === "team") {
      key = getTeamLabel(item) || "Unassigned";
    } else if (groupBy === "env") {
      key = getEnvLabel(item) || "Unassigned";
    } else if (groupBy === "phase") {
      key = item.phase;
    }

    const bucket = map.get(key);
    if (bucket) {
      bucket.push(item);
    } else {
      map.set(key, [item]);
    }
  }

  return Array.from(map.entries())
    .sort(([a], [b]) => {
      if (a === "Unassigned") return 1;
      if (b === "Unassigned") return -1;
      return a.localeCompare(b);
    })
    .map(([key, groupedItems]) => ({
      key,
      label: key,
      items: groupedItems,
    }));
}

export function computeFleetSummary(items: StatusBoardItem[]): FleetSummary {
  const summary: FleetSummary = {
    total: items.length,
    availableNow: 0,
    active: 0,
    hibernated: 0,
    hibernating: 0,
    wakingUp: 0,
    suspended: 0,
    error: 0,
    pending: 0,
  };

  for (const item of items) {
    if (item.availableNow) {
      summary.availableNow += 1;
    }
    switch (item.phase) {
      case "Active":
        summary.active += 1;
        break;
      case "Hibernated":
        summary.hibernated += 1;
        break;
      case "Hibernating":
        summary.hibernating += 1;
        break;
      case "WakingUp":
        summary.wakingUp += 1;
        break;
      case "Suspended":
        summary.suspended += 1;
        break;
      case "Error":
        summary.error += 1;
        break;
      case "Pending":
        summary.pending += 1;
        break;
    }
  }

  return summary;
}
