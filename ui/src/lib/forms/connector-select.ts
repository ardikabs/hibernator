import type { ConnectorSummary } from "@/lib/api/types";

// connectorSelectValue maps a target's connectorRef to the "<namespace>/<name>"
// value of the connector <select>, or "" when no listed connector matches.
// An empty connectorRef namespace means the plan namespace (ConnectorRef
// default), so a same-named connector in another namespace must not match.
export function connectorSelectValue(
  connectors: readonly ConnectorSummary[],
  connectorName: string,
  connectorNamespace: string,
  planNamespace: string,
): string {
  const name = connectorName.trim();
  const namespace = connectorNamespace.trim() || planNamespace.trim();
  if (!name || !namespace) {
    return "";
  }
  const match = connectors.find((c) => c.name === name && c.namespace === namespace);
  return match ? `${match.namespace}/${match.name}` : "";
}
