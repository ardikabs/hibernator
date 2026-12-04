import { describe, expect, it } from "vitest";
import type { Connector } from "@/lib/api/types";
import {
  buildConnectorSpec,
  buildCreateConnectorRequest,
  buildUpdateConnectorRequest,
  connectorFormFromConnector,
  emptyConnectorForm,
  validateConnectorForm,
  type ConnectorFormState,
} from "@/lib/forms/connector-form";

function awsForm(overrides: Partial<ConnectorFormState> = {}): ConnectorFormState {
  return {
    ...emptyConnectorForm(),
    kind: "CloudProvider",
    name: "aws-prod",
    awsAccountId: "123456789012",
    awsRegion: "us-east-1",
    ...overrides,
  };
}

function clusterForm(overrides: Partial<ConnectorFormState> = {}): ConnectorFormState {
  return { ...emptyConnectorForm(), kind: "K8SCluster", name: "staging", ...overrides };
}

describe("emptyConnectorForm", () => {
  it("defaults to the control-plane namespace and IRSA", () => {
    const form = emptyConnectorForm();
    expect(form.namespace).toBe("hibernator-system");
    expect(form.kind).toBe("CloudProvider");
    expect(form.awsAuth).toBe("serviceAccount");
    expect(form.clusterType).toBe("eks");
  });
});

describe("validateConnectorForm", () => {
  it("accepts a complete IRSA CloudProvider", () => {
    expect(validateConnectorForm(awsForm(), "create")).toEqual({});
  });

  it("requires name, namespace, account and region", () => {
    const errors = validateConnectorForm(
      awsForm({ name: " ", namespace: "", awsAccountId: "", awsRegion: "" }),
      "create",
    );
    expect(Object.keys(errors).sort()).toEqual(["awsAccountId", "awsRegion", "name", "namespace"]);
  });

  it("rejects names Kubernetes would refuse", () => {
    expect(validateConnectorForm(awsForm({ name: "AWS_Prod" }), "create").name).toBeDefined();
  });

  it("needs a Secret name for static credentials", () => {
    expect(validateConnectorForm(awsForm({ awsAuth: "static" }), "create").awsSecretName).toBeDefined();
    expect(validateConnectorForm(awsForm({ awsAuth: "both", awsSecretName: "creds" }), "create")).toEqual({});
  });

  it("needs a providerRef for EKS", () => {
    const errors = validateConnectorForm(clusterForm({ eksName: "prod", eksRegion: "us-east-1" }), "create");
    expect(errors.providerName).toBeDefined();
  });

  it("needs project and location for GKE", () => {
    const errors = validateConnectorForm(clusterForm({ clusterType: "gke", gkeName: "c" }), "create");
    expect(Object.keys(errors).sort()).toEqual(["gkeLocation", "gkeProject"]);
  });

  it("needs a kubeconfig Secret unless in-cluster", () => {
    expect(validateConnectorForm(clusterForm({ clusterType: "k8s" }), "create").kubeconfigName).toBeDefined();
    expect(validateConnectorForm(clusterForm({ clusterType: "k8s", k8sAccess: "inCluster" }), "create")).toEqual({});
  });

  it("keeps Secrets in the connector's namespace", () => {
    const aws = awsForm({ awsAuth: "static", awsSecretName: "creds", namespace: "team-a" });
    expect(validateConnectorForm({ ...aws, awsSecretNamespace: "" }, "create")).toEqual({});
    expect(validateConnectorForm({ ...aws, awsSecretNamespace: "team-a" }, "create")).toEqual({});
    expect(validateConnectorForm({ ...aws, awsSecretNamespace: "team-b" }, "create").awsSecretNamespace).toMatch(
      /team-a/,
    );
    const k8s = clusterForm({ clusterType: "k8s", kubeconfigName: "kc", namespace: "team-a" });
    expect(validateConnectorForm({ ...k8s, kubeconfigNamespace: "team-a" }, "edit")).toEqual({});
    expect(validateConnectorForm({ ...k8s, kubeconfigNamespace: "secrets" }, "edit").kubeconfigNamespace).toBeDefined();
    expect(validateConnectorForm({ ...k8s, k8sAccess: "inCluster", kubeconfigNamespace: "secrets" }, "edit")).toEqual({});
  });

  it("does not check identity fields on edit", () => {
    expect(validateConnectorForm(awsForm({ name: "" }), "edit")).toEqual({});
  });
});

describe("buildConnectorSpec", () => {
  it("builds IRSA, static or both auth", () => {
    expect(buildConnectorSpec(awsForm()).cloudProvider?.aws?.auth).toEqual({ serviceAccount: {} });
    expect(
      buildConnectorSpec(awsForm({ awsAuth: "static", awsSecretName: " creds ", awsSecretNamespace: "secrets" }))
        .cloudProvider?.aws?.auth,
    ).toEqual({ static: { secretRef: { name: "creds", namespace: "secrets" } } });
    expect(
      buildConnectorSpec(awsForm({ awsAuth: "both", awsSecretName: "creds" })).cloudProvider?.aws?.auth,
    ).toEqual({ serviceAccount: {}, static: { secretRef: { name: "creds" } } });
  });

  it("omits an empty assume-role ARN and sets only the chosen cluster block", () => {
    const aws = buildConnectorSpec(awsForm({ awsAssumeRoleArn: "  " }));
    expect(aws.cloudProvider?.aws?.assumeRoleArn).toBeUndefined();
    expect(aws.k8sCluster).toBeUndefined();

    const eks = buildConnectorSpec(
      clusterForm({ eksName: "prod", eksRegion: "us-east-1", providerName: "aws-prod", gkeName: "left-over" }),
    );
    expect(eks).toEqual({
      k8sCluster: { providerRef: { name: "aws-prod" }, eks: { name: "prod", region: "us-east-1" } },
    });

    const inCluster = buildConnectorSpec(clusterForm({ clusterType: "k8s", k8sAccess: "inCluster", kubeconfigName: "x" }));
    expect(inCluster).toEqual({ k8sCluster: { k8s: { inCluster: true } } });
  });
});

describe("requests", () => {
  it("builds create and update bodies", () => {
    const form = awsForm({ resourceVersion: "42" });
    const create = buildCreateConnectorRequest(form);
    expect(create.kind).toBe("CloudProvider");
    expect(create.metadata).toEqual({ namespace: "hibernator-system", name: "aws-prod" });
    expect(buildUpdateConnectorRequest(form).metadata).toEqual({ resourceVersion: "42" });
  });
});

describe("connectorFormFromConnector", () => {
  it("round-trips a K8SCluster with a kubeconfig Secret", () => {
    const connector: Connector = {
      kind: "K8SCluster",
      metadata: { namespace: "team-a", name: "staging", resourceVersion: "7" },
      spec: { k8sCluster: { k8s: { kubeconfigRef: { name: "kc", namespace: "secrets" } } } },
      status: { ready: false },
      ownership: { source: "hibernator", editable: true, reason: "" },
      usage: { references: [], hiddenCount: 0 },
    };
    const form = connectorFormFromConnector(connector);
    expect(form).toMatchObject({
      kind: "K8SCluster",
      namespace: "team-a",
      clusterType: "k8s",
      k8sAccess: "kubeconfig",
      kubeconfigName: "kc",
      kubeconfigNamespace: "secrets",
      resourceVersion: "7",
    });
    expect(buildConnectorSpec(form)).toEqual(connector.spec);
  });

  it.each([
    ["kubeconfig", { kubeconfigRef: { name: "kc", namespace: "secrets" } }],
    ["in-cluster", { inCluster: true }],
  ] as const)("keeps the providerRef of a plain K8SCluster using %s access", (_label, k8s) => {
    const connector: Connector = {
      kind: "K8SCluster",
      metadata: { namespace: "team-a", name: "onprem", resourceVersion: "3" },
      spec: { k8sCluster: { providerRef: { name: "aws-prod", namespace: "infra" }, k8s } },
      status: { ready: true },
      ownership: { source: "hibernator", editable: true, reason: "" },
      usage: { references: [], hiddenCount: 0 },
    };
    expect(buildConnectorSpec(connectorFormFromConnector(connector))).toEqual(connector.spec);
  });

  it("round-trips a CloudProvider with both auth methods", () => {
    const connector: Connector = {
      kind: "CloudProvider",
      metadata: { namespace: "team-a", name: "aws" },
      spec: {
        cloudProvider: {
          type: "aws",
          aws: {
            accountId: "1",
            region: "r",
            assumeRoleArn: "arn:aws:iam::1:role/x",
            auth: { serviceAccount: {}, static: { secretRef: { name: "creds" } } },
          },
        },
      },
      status: { ready: true },
      ownership: { source: "hibernator", editable: true, reason: "" },
      usage: { references: [], hiddenCount: 0 },
    };
    const form = connectorFormFromConnector(connector);
    expect(form.awsAuth).toBe("both");
    expect(buildConnectorSpec(form)).toEqual(connector.spec);
  });
});
