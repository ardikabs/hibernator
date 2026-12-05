import { describe, expect, it } from "vitest";
import type { ConnectorSummary } from "@/lib/api/types";
import { connectorSelectValue } from "@/lib/forms/connector-select";

function connector(namespace: string, name: string): ConnectorSummary {
  return { kind: "CloudProvider", namespace, name, ready: true };
}

describe("connectorSelectValue", () => {
  const connectors = [connector("team-b", "aws"), connector("team-a", "aws"), connector("shared", "gcp")];

  it("selects the connector in the explicit connector namespace", () => {
    expect(connectorSelectValue(connectors, "aws", "team-b", "team-a")).toBe("team-b/aws");
  });

  it("defaults an empty connector namespace to the plan namespace", () => {
    expect(connectorSelectValue(connectors, "aws", "", "team-a")).toBe("team-a/aws");
    expect(connectorSelectValue(connectors, " aws ", "  ", " team-a ")).toBe("team-a/aws");
  });

  it("does not select a same-named connector from another namespace", () => {
    // Before the fix this returned "team-c/gcp", a value with no matching <option>.
    expect(connectorSelectValue(connectors, "gcp", "", "team-c")).toBe("");
    expect(connectorSelectValue(connectors, "aws", "team-z", "team-a")).toBe("");
  });

  it("returns empty when nothing is chosen", () => {
    expect(connectorSelectValue(connectors, "", "", "team-a")).toBe("");
    expect(connectorSelectValue(connectors, "aws", "", "")).toBe("");
  });
});
