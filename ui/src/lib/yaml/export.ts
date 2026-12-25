import type {
  Connector,
  CreateConnectorRequest,
  CreateExceptionRequest,
  CreatePlanRequest,
  HibernatePlan,
  ScheduleException,
} from "@/lib/api/types";

const API_VERSION = "hibernator.ardikabs.com/v1alpha1";

const YAML_KEYWORDS = new Set([
  "true",
  "false",
  "null",
  "yes",
  "no",
  "on",
  "off",
  "y",
  "n",
  "~",
]);

function needsQuoting(value: string): boolean {
  if (value.length === 0) {
    return true;
  }
  if (/^\s|\s$/.test(value)) {
    return true;
  }
  if (YAML_KEYWORDS.has(value.toLowerCase())) {
    return true;
  }
  if (/^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/.test(value)) {
    return true;
  }
  if (/^0[xXoObB]/.test(value)) {
    return true;
  }
  // Quote strings containing YAML syntax characters, colons (including HH:MM / RFC3339), or control chars
  if (/[:#{}[\],&*!|>'"%@`\n\r\t\\]/.test(value)) {
    return true;
  }
  if (/^[-?](\s|$)/.test(value)) {
    return true;
  }
  return false;
}

function formatScalar(value: string | number | boolean | null): string {
  if (value === null) {
    return "null";
  }
  if (typeof value === "boolean" || typeof value === "number") {
    return String(value);
  }
  if (needsQuoting(value)) {
    return JSON.stringify(value);
  }
  return value;
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

// Empty objects that carry meaning, such as `serviceAccount: {}` (IRSA), which the
// serializer would otherwise drop as an unset field.
const meaningfulEmpty = new WeakSet<object>();

function cleanEntries(obj: Record<string, unknown>): Array<[string, unknown]> {
  const result: Array<[string, unknown]> = [];
  for (const [key, val] of Object.entries(obj)) {
    if (val === undefined) {
      continue;
    }
    if (
      isPlainObject(val) &&
      !meaningfulEmpty.has(val) &&
      Object.keys(val).every((k) => val[k] === undefined)
    ) {
      continue;
    }
    result.push([key, val]);
  }
  return result;
}

function serializeYaml(value: unknown, indent: number): string {
  const pad = " ".repeat(indent);

  if (value === null || typeof value === "string" || typeof value === "number" || typeof value === "boolean") {
    return formatScalar(value);
  }

  if (Array.isArray(value)) {
    if (value.length === 0) {
      return "[]";
    }
    const lines: string[] = [];
    for (const item of value) {
      if (isPlainObject(item)) {
        const entries = cleanEntries(item);
        if (entries.length === 0) {
          lines.push(`${pad}- {}`);
          continue;
        }
        entries.forEach(([k, v], idx) => {
          const prefix = idx === 0 ? `${pad}- ` : `${pad}  `;
          const keyStr = needsQuoting(k) ? JSON.stringify(k) : k;
          if (isPlainObject(v)) {
            const subEntries = cleanEntries(v);
            if (subEntries.length === 0) {
              lines.push(`${prefix}${keyStr}: {}`);
            } else {
              lines.push(`${prefix}${keyStr}:`);
              lines.push(serializeYaml(v, indent + 4));
            }
          } else if (Array.isArray(v)) {
            if (v.length === 0) {
              lines.push(`${prefix}${keyStr}: []`);
            } else {
              lines.push(`${prefix}${keyStr}:`);
              lines.push(serializeYaml(v, indent + 4));
            }
          } else {
            lines.push(`${prefix}${keyStr}: ${formatScalar(v as string | number | boolean | null)}`);
          }
        });
      } else if (Array.isArray(item)) {
        if (item.length === 0) {
          lines.push(`${pad}- []`);
        } else {
          lines.push(`${pad}-`);
          lines.push(serializeYaml(item, indent + 2));
        }
      } else {
        lines.push(`${pad}- ${formatScalar(item as string | number | boolean | null)}`);
      }
    }
    return lines.join("\n");
  }

  if (isPlainObject(value)) {
    const entries = cleanEntries(value);
    if (entries.length === 0) {
      return "{}";
    }
    const lines: string[] = [];
    for (const [key, val] of entries) {
      const keyStr = needsQuoting(key) ? JSON.stringify(key) : key;
      if (isPlainObject(val)) {
        const subEntries = cleanEntries(val);
        if (subEntries.length === 0) {
          lines.push(`${pad}${keyStr}: {}`);
        } else {
          lines.push(`${pad}${keyStr}:`);
          lines.push(serializeYaml(val, indent + 2));
        }
      } else if (Array.isArray(val)) {
        if (val.length === 0) {
          lines.push(`${pad}${keyStr}: []`);
        } else {
          lines.push(`${pad}${keyStr}:`);
          lines.push(serializeYaml(val, indent + 2));
        }
      } else {
        lines.push(`${pad}${keyStr}: ${formatScalar(val as string | number | boolean | null)}`);
      }
    }
    return lines.join("\n");
  }

  return formatScalar(String(value));
}

function buildCleanMetadata(metadata: {
  name: string;
  namespace: string;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
}): Record<string, unknown> {
  const out: Record<string, unknown> = {
    name: metadata.name,
    namespace: metadata.namespace,
  };
  if (metadata.labels && Object.keys(metadata.labels).length > 0) {
    const sortedLabels: Record<string, string> = {};
    for (const key of Object.keys(metadata.labels).sort()) {
      sortedLabels[key] = metadata.labels[key];
    }
    out.labels = sortedLabels;
  }
  if (metadata.annotations && Object.keys(metadata.annotations).length > 0) {
    const sortedAnnotations: Record<string, string> = {};
    for (const key of Object.keys(metadata.annotations).sort()) {
      if (key === "kubectl.kubernetes.io/last-applied-configuration") {
        continue;
      }
      sortedAnnotations[key] = metadata.annotations[key];
    }
    if (Object.keys(sortedAnnotations).length > 0) {
      out.annotations = sortedAnnotations;
    }
  }
  return out;
}

export function exportHibernatePlanYaml(plan: HibernatePlan | CreatePlanRequest): string {
  if ("yaml" in plan && typeof plan.yaml === "string" && plan.yaml.trim().length > 0) {
    return plan.yaml;
  }

  const manifest: Record<string, unknown> = {
    apiVersion: API_VERSION,
    kind: "HibernatePlan",
    metadata: buildCleanMetadata(plan.metadata),
    spec: plan.spec,
  };

  return `${serializeYaml(manifest, 0)}\n`;
}

export function exportScheduleExceptionYaml(
  exception: ScheduleException | CreateExceptionRequest,
): string {
  if (
    "yaml" in exception &&
    typeof exception.yaml === "string" &&
    exception.yaml.trim().length > 0
  ) {
    return exception.yaml;
  }

  const manifest: Record<string, unknown> = {
    apiVersion: API_VERSION,
    kind: "ScheduleException",
    metadata: buildCleanMetadata(exception.metadata),
    spec: exception.spec,
  };

  return `${serializeYaml(manifest, 0)}\n`;
}

export function exportScheduleExceptionsYaml(
  exceptions: ReadonlyArray<ScheduleException | CreateExceptionRequest>,
): string {
  if (exceptions.length === 0) {
    return "";
  }
  return `${exceptions.map((item) => exportScheduleExceptionYaml(item).trimEnd()).join("\n---\n")}\n`;
}

export function exportConnectorYaml(
  connector: Connector | CreateConnectorRequest,
): string {
  if ("yaml" in connector && typeof connector.yaml === "string" && connector.yaml.trim().length > 0) {
    return connector.yaml;
  }

  let spec: Record<string, unknown> | undefined;
  if (connector.kind === "CloudProvider" && connector.spec.cloudProvider) {
    const cp = connector.spec.cloudProvider;
    spec = { type: cp.type };
    if (cp.aws) {
      const auth: Record<string, unknown> = {};
      if (cp.aws.auth.serviceAccount !== undefined) {
        const irsa = {};
        meaningfulEmpty.add(irsa);
        auth.serviceAccount = irsa;
      }
      auth.static = cp.aws.auth.static;
      spec.aws = {
        accountId: cp.aws.accountId,
        region: cp.aws.region,
        assumeRoleArn: cp.aws.assumeRoleArn,
        auth,
      };
    }
  } else if (connector.kind === "K8SCluster") {
    spec = connector.spec.k8sCluster;
  }

  const manifest: Record<string, unknown> = {
    apiVersion: API_VERSION,
    kind: connector.kind,
    metadata: buildCleanMetadata(connector.metadata),
    spec: spec ?? {},
  };

  return `${serializeYaml(manifest, 0)}\n`;
}

function downloadBlob(filename: string, content: string, type: string): void {
  if (typeof window === "undefined" || typeof document === "undefined") {
    return;
  }
  const blob = new Blob([content], { type });
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  URL.revokeObjectURL(url);
}

export function downloadYamlFile(filename: string, content: string): void {
  const safeName = filename.endsWith(".yaml") || filename.endsWith(".yml") ? filename : `${filename}.yaml`;
  downloadBlob(safeName, content, "application/yaml;charset=utf-8");
}

export function downloadJsonFile(filename: string, content: string): void {
  const safeName = filename.endsWith(".json") ? filename : `${filename}.json`;
  downloadBlob(safeName, content, "application/json;charset=utf-8");
}
