import type { ConnectorKind, ExecutorInfo } from "@/lib/api/types";
import type { ComboboxOption } from "@/lib/forms/combobox";

/** An executor as the forms use it. `schema` is missing when the catalog could not be loaded. */
export type ExecutorSummary = Omit<ExecutorInfo, "schema"> & { schema?: ExecutorInfo["schema"] };

/**
 * Used when GET /api/v1/executors fails: the same executors and wording as
 * pkg/executorparams/catalog.go, without parameter schemas, so parameters fall back to raw JSON.
 */
export const FALLBACK_EXECUTORS: readonly ExecutorSummary[] = [
  { type: "ec2", displayName: "EC2", description: "AWS EC2 instances", connectorKinds: ["CloudProvider"], preview: false },
  { type: "eks", displayName: "EKS", description: "AWS EKS managed node groups", connectorKinds: ["CloudProvider"], preview: false },
  { type: "rds", displayName: "RDS", description: "AWS RDS instances and clusters", connectorKinds: ["CloudProvider"], preview: false },
  { type: "karpenter", displayName: "Karpenter", description: "Karpenter node pools", connectorKinds: ["K8SCluster"], preview: false },
  {
    type: "workloadscaler",
    displayName: "Workload scaler",
    description: "Kubernetes workload scaling via scale subresource",
    connectorKinds: ["K8SCluster"],
    preview: false,
  },
  {
    type: "gke",
    displayName: "GKE",
    description: "GCP GKE clusters (pending API integration)",
    connectorKinds: ["K8SCluster"],
    preview: true,
  },
  {
    type: "cloudsql",
    displayName: "Cloud SQL",
    description: "GCP Cloud SQL instances (pending API integration)",
    connectorKinds: ["CloudProvider", "K8SCluster"],
    preview: true,
  },
  {
    type: "noop",
    displayName: "No-op",
    description: "No-operation executor for testing without external dependencies",
    connectorKinds: ["CloudProvider", "K8SCluster"],
    preview: false,
  },
];

export function findExecutor(executors: readonly ExecutorSummary[], type: string): ExecutorSummary | undefined {
  const t = type.trim();
  return executors.find((e) => e.type === t);
}

/**
 * React key for a target's parameters editor: the executor the typed type resolves to, or ""
 * when it names none. Keying on the raw text would remount the editor, and drop its state, on
 * every keystroke; this remounts it only when the executor actually changes.
 */
export function executorEditorKey(executors: readonly ExecutorSummary[], type: string): string {
  return findExecutor(executors, type)?.type ?? "";
}

/** Combobox options for the executor type. Executors that need another connector kind are marked. */
export function executorOptions(executors: readonly ExecutorSummary[], connectorKind: ConnectorKind): ComboboxOption[] {
  return executors.map((e) => ({
    value: e.type,
    label: e.type,
    description: `${e.displayName}: ${e.description}`,
    meta: e.preview ? "Preview" : undefined,
    note: e.connectorKinds.includes(connectorKind) ? undefined : `Needs a ${e.connectorKinds.join(" or ")} connector`,
  }));
}
