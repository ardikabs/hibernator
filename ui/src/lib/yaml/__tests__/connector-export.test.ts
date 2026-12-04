import { describe, expect, it } from "vitest";
import { exportConnectorYaml } from "@/lib/yaml/export";

describe("exportConnectorYaml", () => {
  it("keeps the empty serviceAccount block that turns on IRSA", () => {
    const yaml = exportConnectorYaml({
      kind: "CloudProvider",
      metadata: { namespace: "hibernator-system", name: "aws-prod" },
      spec: {
        cloudProvider: {
          type: "aws",
          aws: { accountId: "123456789012", region: "us-east-1", auth: { serviceAccount: {} } },
        },
      },
    });
    expect(yaml).toBe(
      [
        "apiVersion: hibernator.ardikabs.com/v1alpha1",
        "kind: CloudProvider",
        "metadata:",
        "  name: aws-prod",
        "  namespace: hibernator-system",
        "spec:",
        "  type: aws",
        "  aws:",
        '    accountId: "123456789012"',
        "    region: us-east-1",
        "    auth:",
        "      serviceAccount: {}",
        "",
      ].join("\n"),
    );
  });

  it("writes the K8SCluster spec unwrapped and prefers the server's YAML", () => {
    const yaml = exportConnectorYaml({
      kind: "K8SCluster",
      metadata: { namespace: "team-a", name: "staging" },
      spec: { k8sCluster: { k8s: { kubeconfigRef: { name: "kc" } } } },
    });
    expect(yaml).toContain("kind: K8SCluster");
    expect(yaml).toContain("spec:\n  k8s:\n    kubeconfigRef:\n      name: kc\n");
    expect(yaml).not.toContain("k8sCluster");

    expect(
      exportConnectorYaml({
        kind: "K8SCluster",
        metadata: { namespace: "team-a", name: "staging" },
        spec: {},
        status: { ready: true },
        ownership: { source: "naked", editable: true, reason: "" },
        usage: { references: [], hiddenCount: 0 },
        yaml: "from: server\n",
      }),
    ).toBe("from: server\n");
  });
});
