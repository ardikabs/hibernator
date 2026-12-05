import type { OwnershipInfo } from "@/lib/api/types";

export function formatOwnershipLabel(ownership: OwnershipInfo): string {
  if (ownership.source === "gitops") {
    const tool = formatGitOpsTool(ownership.tool);
    return `GitOps: ${tool}`;
  }
  if (ownership.source === "hibernator") {
    return "Managed by Hibernator";
  }
  return "Naked (kubectl)";
}

export function formatGitOpsTool(tool?: string): string {
  if (!tool) {
    return "GitOps";
  }
  const normalized = tool.toLowerCase();
  if (normalized === "argocd") {
    return "Argo CD";
  }
  if (normalized === "flux") {
    return "Flux";
  }
  return tool;
}

export interface OwnershipBadgeProps {
  ownership: OwnershipInfo;
  showReference?: boolean;
}

export function OwnershipBadge({ ownership, showReference = false }: OwnershipBadgeProps) {
  const label = formatOwnershipLabel(ownership);
  const tone =
    ownership.source === "gitops"
      ? "gitops"
      : ownership.source === "hibernator"
        ? "hibernator"
        : "naked";

  return (
    <span
      className={`ownership-badge ownership-badge--${tone}`}
      title={ownership.reason}
      data-ownership-source={ownership.source}
      data-editable={ownership.editable ? "true" : "false"}
    >
      <span>{label}</span>
      {showReference && ownership.reference ? (
        <span className="ownership-badge__ref">{ownership.reference}</span>
      ) : null}
    </span>
  );
}
