import type {
  Connector,
  ConnectorKind,
  ConnectorSpec,
  CreateConnectorRequest,
  K8SClusterType,
  SecretReference,
  UpdateConnectorRequest,
} from "@/lib/api/types";
import { DEFAULT_NAMESPACE } from "@/lib/forms/defaults";

// The form never holds credentials: a Secret is named, and its contents stay wherever the
// cluster keeps them. These rules match the API server's validateConnectorSpec.

export type AwsAuthChoice = "serviceAccount" | "static" | "both";
export type K8sAccessChoice = "kubeconfig" | "inCluster";

export interface ConnectorFormState {
  kind: ConnectorKind;
  namespace: string;
  name: string;
  resourceVersion?: string;

  awsAccountId: string;
  awsRegion: string;
  awsAssumeRoleArn: string;
  awsAuth: AwsAuthChoice;
  awsSecretName: string;
  awsSecretNamespace: string;

  clusterType: K8SClusterType;
  providerName: string;
  providerNamespace: string;
  eksName: string;
  eksRegion: string;
  gkeName: string;
  gkeProject: string;
  gkeLocation: string;
  k8sAccess: K8sAccessChoice;
  kubeconfigName: string;
  kubeconfigNamespace: string;
}

export type ConnectorFormField = keyof ConnectorFormState;
export type ConnectorFormErrors = Partial<Record<ConnectorFormField, string>>;

export function emptyConnectorForm(namespace: string = DEFAULT_NAMESPACE): ConnectorFormState {
  return {
    kind: "CloudProvider",
    namespace,
    name: "",
    awsAccountId: "",
    awsRegion: "",
    awsAssumeRoleArn: "",
    awsAuth: "serviceAccount",
    awsSecretName: "",
    awsSecretNamespace: "",
    clusterType: "eks",
    providerName: "",
    providerNamespace: "",
    eksName: "",
    eksRegion: "",
    gkeName: "",
    gkeProject: "",
    gkeLocation: "",
    k8sAccess: "kubeconfig",
    kubeconfigName: "",
    kubeconfigNamespace: "",
  };
}

// DNS-1123 subdomain, as the API server enforces for object names.
const DNS_SUBDOMAIN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/;
const DNS_LABEL = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

function blank(value: string): boolean {
  return value.trim() === "";
}

export function validateConnectorForm(
  state: ConnectorFormState,
  mode: "create" | "edit",
): ConnectorFormErrors {
  const errors: ConnectorFormErrors = {};
  const require = (field: ConnectorFormField, value: string, message: string) => {
    if (blank(value)) {
      errors[field] = message;
    }
  };

  if (mode === "create") {
    const name = state.name.trim();
    const namespace = state.namespace.trim();
    if (!name) {
      errors.name = "Name is required.";
    } else if (name.length > 253 || !DNS_SUBDOMAIN.test(name)) {
      errors.name = "Use lowercase letters, digits, '-' and '.', starting and ending with a letter or digit.";
    }
    if (!namespace) {
      errors.namespace = "Namespace is required.";
    } else if (namespace.length > 63 || !DNS_LABEL.test(namespace)) {
      errors.namespace = "Use lowercase letters, digits and '-', starting and ending with a letter or digit.";
    }
  }

  // The API refuses Secrets outside the connector's namespace: Secrets are not in the access
  // policy, so no role could allow borrowing another namespace's credentials.
  const ownNamespace = state.namespace.trim();
  const sameNamespaceSecret = (field: ConnectorFormField, value: string) => {
    const ns = value.trim();
    if (ns !== "" && ns !== ownNamespace) {
      errors[field] = ownNamespace
        ? `The Secret must be in the connector's namespace, ${ownNamespace}. Leave this empty or enter ${ownNamespace}.`
        : "The Secret must be in the connector's namespace. Leave this empty.";
    }
  };

  if (state.kind === "CloudProvider") {
    require("awsAccountId", state.awsAccountId, "AWS account ID is required.");
    require("awsRegion", state.awsRegion, "Region is required.");
    if (state.awsAuth !== "serviceAccount") {
      require("awsSecretName", state.awsSecretName, "Name the Secret that holds the AWS access keys.");
      sameNamespaceSecret("awsSecretNamespace", state.awsSecretNamespace);
    }
    return errors;
  }

  switch (state.clusterType) {
    case "eks":
      require("eksName", state.eksName, "EKS cluster name is required.");
      require("eksRegion", state.eksRegion, "Region is required.");
      require("providerName", state.providerName, "EKS needs a CloudProvider for its AWS credentials.");
      break;
    case "gke":
      require("gkeName", state.gkeName, "GKE cluster name is required.");
      require("gkeProject", state.gkeProject, "GCP project is required.");
      require("gkeLocation", state.gkeLocation, "Location is required.");
      break;
    case "k8s":
      if (state.k8sAccess === "kubeconfig") {
        require("kubeconfigName", state.kubeconfigName, "Name the Secret that holds the kubeconfig.");
        sameNamespaceSecret("kubeconfigNamespace", state.kubeconfigNamespace);
      }
      break;
  }
  return errors;
}

function secretRef(name: string, namespace: string): SecretReference {
  const ref: SecretReference = { name: name.trim() };
  if (!blank(namespace)) {
    ref.namespace = namespace.trim();
  }
  return ref;
}

// buildConnectorSpec includes only the fields for the chosen kind and type, so values left
// in hidden fields after switching type never reach the API.
export function buildConnectorSpec(state: ConnectorFormState): ConnectorSpec {
  if (state.kind === "CloudProvider") {
    const auth: NonNullable<NonNullable<ConnectorSpec["cloudProvider"]>["aws"]>["auth"] = {};
    if (state.awsAuth !== "static") {
      auth.serviceAccount = {};
    }
    if (state.awsAuth !== "serviceAccount") {
      auth.static = { secretRef: secretRef(state.awsSecretName, state.awsSecretNamespace) };
    }
    const aws: NonNullable<NonNullable<ConnectorSpec["cloudProvider"]>["aws"]> = {
      accountId: state.awsAccountId.trim(),
      region: state.awsRegion.trim(),
      auth,
    };
    if (!blank(state.awsAssumeRoleArn)) {
      aws.assumeRoleArn = state.awsAssumeRoleArn.trim();
    }
    return { cloudProvider: { type: "aws", aws } };
  }

  const cluster: NonNullable<ConnectorSpec["k8sCluster"]> = {};
  switch (state.clusterType) {
    case "eks":
      cluster.providerRef = secretRef(state.providerName, state.providerNamespace);
      cluster.eks = { name: state.eksName.trim(), region: state.eksRegion.trim() };
      break;
    case "gke":
      if (!blank(state.providerName)) {
        cluster.providerRef = secretRef(state.providerName, state.providerNamespace);
      }
      cluster.gke = {
        name: state.gkeName.trim(),
        project: state.gkeProject.trim(),
        location: state.gkeLocation.trim(),
      };
      break;
    case "k8s":
      // Optional for generic clusters. PUT replaces the whole spec, so a loaded one must go back.
      if (!blank(state.providerName)) {
        cluster.providerRef = secretRef(state.providerName, state.providerNamespace);
      }
      cluster.k8s =
        state.k8sAccess === "inCluster"
          ? { inCluster: true }
          : { kubeconfigRef: secretRef(state.kubeconfigName, state.kubeconfigNamespace) };
      break;
  }
  return { k8sCluster: cluster };
}

export function buildCreateConnectorRequest(state: ConnectorFormState): CreateConnectorRequest {
  return {
    kind: state.kind,
    metadata: { namespace: state.namespace.trim(), name: state.name.trim() },
    spec: buildConnectorSpec(state),
  };
}

export function buildUpdateConnectorRequest(state: ConnectorFormState): UpdateConnectorRequest {
  return {
    metadata: state.resourceVersion ? { resourceVersion: state.resourceVersion } : undefined,
    spec: buildConnectorSpec(state),
  };
}

export function connectorFormFromConnector(connector: Connector): ConnectorFormState {
  const form = emptyConnectorForm(connector.metadata.namespace);
  form.kind = connector.kind;
  form.name = connector.metadata.name;
  form.resourceVersion = connector.metadata.resourceVersion;

  const aws = connector.spec.cloudProvider?.aws;
  if (aws) {
    form.awsAccountId = aws.accountId;
    form.awsRegion = aws.region;
    form.awsAssumeRoleArn = aws.assumeRoleArn ?? "";
    const irsa = aws.auth.serviceAccount !== undefined;
    const keys = aws.auth.static !== undefined;
    form.awsAuth = irsa && keys ? "both" : keys ? "static" : "serviceAccount";
    form.awsSecretName = aws.auth.static?.secretRef.name ?? "";
    form.awsSecretNamespace = aws.auth.static?.secretRef.namespace ?? "";
  }

  const cluster = connector.spec.k8sCluster;
  if (cluster) {
    form.providerName = cluster.providerRef?.name ?? "";
    form.providerNamespace = cluster.providerRef?.namespace ?? "";
    if (cluster.eks) {
      form.clusterType = "eks";
      form.eksName = cluster.eks.name;
      form.eksRegion = cluster.eks.region;
    } else if (cluster.gke) {
      form.clusterType = "gke";
      form.gkeName = cluster.gke.name;
      form.gkeProject = cluster.gke.project;
      form.gkeLocation = cluster.gke.location;
    } else if (cluster.k8s) {
      form.clusterType = "k8s";
      form.k8sAccess = cluster.k8s.inCluster ? "inCluster" : "kubeconfig";
      form.kubeconfigName = cluster.k8s.kubeconfigRef?.name ?? "";
      form.kubeconfigNamespace = cluster.k8s.kubeconfigRef?.namespace ?? "";
    }
  }
  return form;
}
