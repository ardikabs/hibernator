"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { AppLink } from "@/components/app-link";
import { useParams } from "next/navigation";
import { useAppRouter } from "@/components/use-app-router";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type Connector,
  type ConnectorKind,
  type ConnectorUsage,
  type ParsedApiError,
} from "@/lib/api/types";
import {
  connectorHref,
  connectorReadyBadge,
  connectorTypeLabel,
  connectorUsageCount,
  deleteBlockedReason,
  readyConditionReason,
} from "@/lib/views/connectors";
import { downloadYamlFile, exportConnectorYaml } from "@/lib/yaml/export";
import { ConfirmDeleteDialog } from "@/components/confirm-delete-dialog";
import { useFleetEvents } from "@/components/fleet-events-context";
import { formatGitOpsTool, OwnershipBadge } from "@/components/ownership-badge";
import { StatusBadge } from "@/components/status-badge";
import { TimezoneTimestamp } from "@/components/timezone-timestamp";
import {
  describeConnectorDeletion,
  shouldSurfaceDeleteErrorOnPage,
} from "@/lib/views/delete-confirmation";

function decodeParam(value: string | string[] | undefined): string {
  const raw = Array.isArray(value) ? value[0] ?? "" : value ?? "";
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

function isConnectorKind(value: string): value is ConnectorKind {
  return value === "CloudProvider" || value === "K8SCluster";
}

function Detail({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt>{label}</dt>
      <dd>{children}</dd>
    </>
  );
}

function SecretName({ name, namespace, fallbackNamespace }: { name: string; namespace?: string; fallbackNamespace: string }) {
  return (
    <span className="mono">
      {namespace || fallbackNamespace}/{name}{" "}
      <span className="muted" style={{ fontFamily: "inherit" }}>
        (Secret, contents not shown)
      </span>
    </span>
  );
}

function SpecDetails({ connector }: { connector: Connector }) {
  const ns = connector.metadata.namespace;
  const aws = connector.spec.cloudProvider?.aws;
  const cluster = connector.spec.k8sCluster;
  return (
    <dl className="detail-list">
      <Detail label="Type">{connectorTypeLabel({ kind: connector.kind, providerType: connector.spec.cloudProvider?.type, clusterType: connector.status.clusterType })}</Detail>
      {aws ? (
        <>
          <Detail label="Account ID">
            <span className="mono">{aws.accountId}</span>
          </Detail>
          <Detail label="Region">
            <span className="mono">{aws.region}</span>
          </Detail>
          <Detail label="Role to assume">
            {aws.assumeRoleArn ? <span className="mono">{aws.assumeRoleArn}</span> : <span className="muted">None</span>}
          </Detail>
          <Detail label="Credentials">
            <div className="stack" style={{ gap: "0.2rem" }}>
              {aws.auth.serviceAccount !== undefined ? <span>IRSA (runner ServiceAccount)</span> : null}
              {aws.auth.static ? (
                <SecretName name={aws.auth.static.secretRef.name} namespace={aws.auth.static.secretRef.namespace} fallbackNamespace={ns} />
              ) : null}
            </div>
          </Detail>
        </>
      ) : null}
      {cluster?.eks ? (
        <>
          <Detail label="EKS cluster">
            <span className="mono">{cluster.eks.name}</span>
          </Detail>
          <Detail label="Region">
            <span className="mono">{cluster.eks.region}</span>
          </Detail>
        </>
      ) : null}
      {cluster?.gke ? (
        <>
          <Detail label="GKE cluster">
            <span className="mono">{cluster.gke.name}</span>
          </Detail>
          <Detail label="Project">
            <span className="mono">{cluster.gke.project}</span>
          </Detail>
          <Detail label="Location">
            <span className="mono">{cluster.gke.location}</span>
          </Detail>
        </>
      ) : null}
      {cluster?.k8s ? (
        <Detail label="Access">
          {cluster.k8s.inCluster ? (
            <span>In-cluster (runner ServiceAccount)</span>
          ) : cluster.k8s.kubeconfigRef ? (
            <SecretName name={cluster.k8s.kubeconfigRef.name} namespace={cluster.k8s.kubeconfigRef.namespace} fallbackNamespace={ns} />
          ) : (
            <span className="muted">Not set</span>
          )}
        </Detail>
      ) : null}
      {cluster?.providerRef ? (
        <Detail label="CloudProvider">
          <AppLink
            href={connectorHref("CloudProvider", cluster.providerRef.namespace || ns, cluster.providerRef.name)}
            className="mono"
          >
            {cluster.providerRef.namespace || ns}/{cluster.providerRef.name}
          </AppLink>
        </Detail>
      ) : null}
    </dl>
  );
}

function UsageList({ usage }: { usage: ConnectorUsage | undefined }) {
  if (!usage) {
    return (
      <p className="muted" style={{ margin: 0, fontSize: "0.85rem" }} data-usage-unavailable="true">
        Usage unavailable. The server could not check which plans or clusters reference this connector, so
        deletion is off until it can.
      </p>
    );
  }
  if (usage.references.length === 0 && usage.hiddenCount === 0) {
    return (
      <p className="muted" style={{ margin: 0, fontSize: "0.85rem" }}>
        Nothing uses this connector yet.
      </p>
    );
  }
  return (
    <div className="stack" style={{ gap: "0.45rem" }}>
      {usage.references.length > 0 ? (
        <ul className="usage-list">
          {usage.references.map((ref) => {
            const href =
              ref.kind === "HibernatePlan"
                ? `/plans/${encodeURIComponent(ref.namespace)}/${encodeURIComponent(ref.name)}`
                : connectorHref("K8SCluster", ref.namespace, ref.name);
            return (
              <li key={`${ref.kind}/${ref.namespace}/${ref.name}`}>
                <span className="tag">{ref.kind === "HibernatePlan" ? "Plan" : "K8SCluster"}</span>
                <AppLink href={href} className="mono">
                  {ref.namespace}/{ref.name}
                </AppLink>
                {ref.targets && ref.targets.length > 0 ? (
                  <span className="muted" style={{ fontSize: "0.8rem" }}>
                    {ref.targets.length === 1 ? "target" : "targets"} {ref.targets.join(", ")}
                  </span>
                ) : null}
              </li>
            );
          })}
        </ul>
      ) : null}
      {usage.hiddenCount > 0 ? (
        <p className="field__hint" style={{ margin: 0 }}>
          {usage.hiddenCount === 1
            ? "1 more object you cannot see also uses it."
            : `${usage.hiddenCount} more objects you cannot see also use it.`}
        </p>
      ) : null}
    </div>
  );
}

export default function ConnectorDetailPage() {
  const params = useParams<{ kind: string; namespace: string; name: string }>();
  const router = useAppRouter();
  const rawKind = decodeParam(params?.kind);
  const namespace = decodeParam(params?.namespace);
  const name = decodeParam(params?.name);
  const kind = isConnectorKind(rawKind) ? rawKind : null;

  const { revision, lastEvent } = useFleetEvents();
  const [connector, setConnector] = useState<Connector | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const [actionError, setActionError] = useState<ParsedApiError | null>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [copyFeedback, setCopyFeedback] = useState("");
  const loadedRef = useRef(false);

  const load = useCallback(async () => {
    if (!kind || !namespace || !name) {
      setLoading(false);
      return;
    }
    if (!loadedRef.current) {
      setLoading(true);
    }
    try {
      const { data, error: apiErr, response } = await createBrowserApiClient().GET(
        "/api/v1/connectors/{kind}/{namespace}/{name}",
        { params: { path: { kind, namespace, name } } },
      );
      if (apiErr || !data) {
        const parsed = parseApiError(apiErr, response.status);
        // Keep the last good view on a failed refresh, unless the connector is gone.
        if (!loadedRef.current || parsed.status === 404) {
          setConnector(null);
          setError(parsed);
        }
        return;
      }
      loadedRef.current = true;
      setConnector(data);
      setError(null);
    } catch {
      if (!loadedRef.current) {
        setError({ status: 500, code: "network_error", message: "Unable to load the connector from the API server." });
      }
    } finally {
      setLoading(false);
    }
  }, [kind, namespace, name]);

  useEffect(() => {
    void load();
  }, [load]);

  // Probe results arrive as connector events; plan events can change who uses it.
  const handledRevisionRef = useRef(revision);
  useEffect(() => {
    if (revision === handledRevisionRef.current) {
      return;
    }
    handledRevisionRef.current = revision;
    if (!lastEvent) {
      return;
    }
    if (lastEvent.type.startsWith("connector.") || lastEvent.type.startsWith("plan.")) {
      void load();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [revision]);

  const yaml = useMemo(() => (connector ? exportConnectorYaml(connector) : ""), [connector]);
  const blocked = connector ? deleteBlockedReason(connector) : undefined;

  useEffect(() => {
    if (blocked) {
      setConfirmDelete(false);
    }
  }, [blocked]);

  async function handleCopyYaml() {
    try {
      await navigator.clipboard.writeText(yaml);
      setCopyFeedback("Copied YAML to clipboard.");
      window.setTimeout(() => setCopyFeedback(""), 2500);
    } catch {
      setCopyFeedback("Clipboard access denied. Use Download YAML instead.");
    }
  }

  async function deleteConnector(): Promise<ParsedApiError | null> {
    if (!connector || !kind) {
      return null;
    }
    setActionError(null);
    try {
      const { error: apiErr, response } = await createBrowserApiClient().DELETE(
        "/api/v1/connectors/{kind}/{namespace}/{name}",
        { params: { path: { kind, namespace, name } } },
      );
      if (apiErr || !response.ok) {
        const parsed = parseApiError(apiErr, response.status);
        // Someone started using it since the page loaded: show who.
        if (parsed.code === "connector_in_use" && parsed.usage) {
          const usage = parsed.usage;
          setConnector((prev) => (prev ? { ...prev, usage } : prev));
        }
        return parsed;
      }
      return null;
    } catch {
      return {
        status: 500,
        code: "network_error",
        message: "Failed to delete the connector due to a network error.",
      };
    }
  }

  function handleDeleteError(err: ParsedApiError): boolean {
    if (shouldSurfaceDeleteErrorOnPage(err)) {
      setConfirmDelete(false);
      setActionError(err);
      return true;
    }
    return false;
  }

  const breadcrumb = (
    <nav className="breadcrumb" aria-label="Breadcrumb">
      <AppLink href="/connectors">Connectors</AppLink>
      <span>/</span>
      <span>{namespace}</span>
      <span>/</span>
      <span>{name}</span>
    </nav>
  );

  if (loading) {
    return (
      <div className="state-box" role="status">
        <h1 className="state-box__title">Loading connector...</h1>
        <p className="state-box__message">
          Fetching spec and probe status for {namespace}/{name}.
        </p>
      </div>
    );
  }

  if (!kind || error || !connector) {
    const title = !kind ? "Unknown connector kind" : error?.status === 404 ? "Connector not found" : "Unable to load connector";
    return (
      <div className="stack">
        {breadcrumb}
        <div className="state-box" role="alert">
          <h1 className="state-box__title">{title}</h1>
          <p className="state-box__message">
            {!kind ? `"${rawKind}" is not CloudProvider or K8SCluster.` : error?.message ?? "The connector could not be loaded."}
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            {kind ? (
              <button type="button" className="btn btn--primary" onClick={() => void load()}>
                Retry
              </button>
            ) : null}
            <AppLink href="/connectors" className="btn">
              Back to Connectors
            </AppLink>
          </div>
        </div>
      </div>
    );
  }

  const editable = connector.ownership.editable;
  const badge = connectorReadyBadge({ ...connector.status, readyReason: readyConditionReason(connector.status) });
  const usageCount = connectorUsageCount(connector);
  const editHref = `${connectorHref(connector.kind, connector.metadata.namespace, connector.metadata.name)}/edit`;
  const access = connector.status.executorAccess ?? [];
  const conditions = connector.status.conditions ?? [];

  return (
    <div className="stack">
      <div>
        {breadcrumb}
        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <div className="row" style={{ gap: "0.6rem", marginBottom: "0.35rem" }}>
              <h1 className="page-title">{connector.metadata.name}</h1>
              <StatusBadge status={badge.status} label={badge.label} />
              <OwnershipBadge ownership={connector.ownership} showReference />
            </div>
            <p className="page-subtitle">
              {connector.kind} in <span className="mono">{connector.metadata.namespace}</span>
              {connector.status.lastProbeTime ? (
                <>
                  {" "}
                  | Last probe:{" "}
                  <TimezoneTimestamp iso={connector.status.lastProbeTime} planTimezone="UTC" inline />
                </>
              ) : (
                " | Not probed yet"
              )}
            </p>
          </div>
          <div className="actions">
            {editable ? (
              <AppLink href={editHref} className="btn btn--sm">
                Edit
              </AppLink>
            ) : (
              <button type="button" className="btn btn--sm" disabled title={connector.ownership.reason}>
                Edit
              </button>
            )}
            <button type="button" className="btn btn--sm" onClick={handleCopyYaml}>
              Copy YAML
            </button>
            <button
              type="button"
              className="btn btn--sm"
              onClick={() => downloadYamlFile(`${connector.metadata.name}.yaml`, yaml)}
            >
              Download YAML
            </button>
            <button
              type="button"
              className="btn btn--danger btn--sm"
              disabled={Boolean(blocked)}
              title={blocked ?? "Delete this connector"}
              aria-describedby={blocked ? "connector-delete-blocked" : undefined}
              onClick={() => setConfirmDelete(true)}
            >
              Delete
            </button>
          </div>
        </div>
        {copyFeedback ? (
          <div className="field__hint" style={{ marginTop: "0.4rem" }}>
            {copyFeedback}
          </div>
        ) : null}
        {blocked && editable ? (
          <p id="connector-delete-blocked" className="field__hint" style={{ margin: "0.4rem 0 0", textAlign: "right" }}>
            Delete is off: {blocked}
          </p>
        ) : null}
      </div>

      {!editable ? (
        <div className="banner banner--warning" role="status" data-gitops-readonly="true">
          Managed by {formatGitOpsTool(connector.ownership.tool)}
          {connector.ownership.reference ? ` (${connector.ownership.reference})` : ""}. Edits and deletion are
          disabled to prevent GitOps drift; change it in its Git repository.
        </div>
      ) : null}

      {actionError ? (
        <div className="banner banner--error" role="alert" data-conflict-error={actionError.status === 409 ? "true" : undefined}>
          <strong>{actionError.code === "connector_in_use" ? "Still in use: " : `Error (${actionError.status}): `}</strong>
          <span>{actionError.message}</span>
        </div>
      ) : null}

      {connector.status.message ? (
        <div className={badge.status === "Error" ? "banner banner--error" : "banner banner--info"} role="status">
          <strong>Probe: </strong>
          <span>{connector.status.message}</span>
        </div>
      ) : null}

      <div className="grid-2">
        <section className="panel" aria-labelledby="connector-spec-heading">
          <h2 id="connector-spec-heading" className="section-title">
            Spec
          </h2>
          <SpecDetails connector={connector} />
        </section>

        <section className="panel" aria-labelledby="connector-usage-heading">
          <h2 id="connector-usage-heading" className="section-title">
            {usageCount === undefined ? "Used by" : `Used by (${usageCount})`}
          </h2>
          <UsageList usage={connector.usage} />
        </section>
      </div>

      <section className="panel" aria-labelledby="connector-access-heading">
        <div className="panel__header">
          <h2 id="connector-access-heading" className="section-title" style={{ margin: 0 }}>
            Executor access
          </h2>
          {connector.status.lastValidated ? (
            <span className="field__hint">
              Checked <TimezoneTimestamp iso={connector.status.lastValidated} planTimezone="UTC" inline />
            </span>
          ) : null}
        </div>
        {access.length === 0 ? (
          <p className="muted" style={{ margin: 0, fontSize: "0.85rem" }}>
            No executor checks yet. The controller probes connectors that an active plan uses.
          </p>
        ) : (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Executor</th>
                  <th>Access</th>
                  <th>Checked by</th>
                  <th>Detail</th>
                </tr>
              </thead>
              <tbody>
                {access.map((a) => (
                  <tr key={a.type}>
                    <td className="mono">{a.type}</td>
                    <td>
                      <StatusBadge status={a.allowed ? "Ready" : "Error"} label={a.allowed ? "Allowed" : "Denied"} compact />
                    </td>
                    <td className="muted">{a.verification ?? "None"}</td>
                    <td style={{ fontSize: "0.82rem" }}>
                      {[a.reason, a.message].filter(Boolean).join(": ") || <span className="muted">None</span>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="panel" aria-labelledby="connector-conditions-heading">
        <h2 id="connector-conditions-heading" className="section-title">
          Conditions
        </h2>
        {conditions.length === 0 ? (
          <p className="muted" style={{ margin: 0, fontSize: "0.85rem" }}>
            No conditions reported.
          </p>
        ) : (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Type</th>
                  <th>Status</th>
                  <th>Reason</th>
                  <th>Message</th>
                  <th>Changed</th>
                </tr>
              </thead>
              <tbody>
                {conditions.map((c) => (
                  <tr key={c.type}>
                    <td className="mono">{c.type}</td>
                    <td>{c.status}</td>
                    <td>{c.reason ?? ""}</td>
                    <td style={{ fontSize: "0.82rem" }}>{c.message ?? ""}</td>
                    <td style={{ fontSize: "0.82rem" }}>
                      {c.lastTransitionTime ? (
                        <TimezoneTimestamp iso={c.lastTransitionTime} planTimezone="UTC" inline />
                      ) : null}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="panel" aria-labelledby="connector-yaml-heading">
        <h2 id="connector-yaml-heading" className="section-title">
          GitOps YAML manifest
        </h2>
        <pre className="yaml-block">
          <code>{yaml}</code>
        </pre>
      </section>

      {confirmDelete && !blocked ? (
        <ConfirmDeleteDialog
          noun={connector.kind}
          namespace={connector.metadata.namespace}
          name={connector.metadata.name}
          consequences={describeConnectorDeletion(connector)}
          onConfirm={deleteConnector}
          onError={handleDeleteError}
          onCancel={() => setConfirmDelete(false)}
          onDeleted={() => {
            setConfirmDelete(false);
            router.push("/connectors");
          }}
        />
      ) : null}
    </div>
  );
}
