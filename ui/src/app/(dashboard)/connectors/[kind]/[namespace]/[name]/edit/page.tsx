"use client";

import { useCallback, useEffect, useState } from "react";
import { AppLink } from "@/components/app-link";
import { useParams } from "next/navigation";
import { useAppRouter } from "@/components/use-app-router";
import { createBrowserApiClient } from "@/lib/api/client";
import { parseApiError, type Connector, type ParsedApiError } from "@/lib/api/types";
import { ConnectorForm } from "@/components/connector-form";
import { connectorHref } from "@/lib/views/connectors";

function decodeParam(value: string | string[] | undefined): string {
  const raw = Array.isArray(value) ? value[0] ?? "" : value ?? "";
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

export default function EditConnectorPage() {
  const params = useParams<{ kind: string; namespace: string; name: string }>();
  const router = useAppRouter();
  const kind = decodeParam(params?.kind);
  const namespace = decodeParam(params?.namespace);
  const name = decodeParam(params?.name);

  const [connector, setConnector] = useState<Connector | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ParsedApiError | null>(null);

  const load = useCallback(async () => {
    if (kind !== "CloudProvider" && kind !== "K8SCluster") {
      setError({ status: 400, code: "bad_request", message: `"${kind}" is not CloudProvider or K8SCluster.` });
      setLoading(false);
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const { data, error: apiErr, response } = await createBrowserApiClient().GET(
        "/api/v1/connectors/{kind}/{namespace}/{name}",
        { params: { path: { kind, namespace, name } } },
      );
      if (apiErr || !data) {
        setError(parseApiError(apiErr, response.status));
        return;
      }
      setConnector(data);
    } catch {
      setError({ status: 500, code: "network_error", message: "Unable to load the connector from the API server." });
    } finally {
      setLoading(false);
    }
  }, [kind, namespace, name]);

  useEffect(() => {
    void load();
  }, [load]);

  const detailHref =
    kind === "CloudProvider" || kind === "K8SCluster" ? connectorHref(kind, namespace, name) : "/connectors";

  const breadcrumb = (
    <nav className="breadcrumb" aria-label="Breadcrumb">
      <AppLink href="/connectors">Connectors</AppLink>
      <span>/</span>
      <AppLink href={detailHref}>
        {namespace}/{name}
      </AppLink>
      <span>/</span>
      <span>Edit</span>
    </nav>
  );

  if (loading) {
    return (
      <div className="state-box" role="status">
        <h1 className="state-box__title">Loading connector...</h1>
        <p className="state-box__message">Fetching the current spec for {namespace}/{name}.</p>
      </div>
    );
  }

  if (error || !connector) {
    return (
      <div className="stack">
        {breadcrumb}
        <div className="state-box" role="alert">
          <h1 className="state-box__title">
            {error?.status === 404 ? "Connector not found" : "Unable to load connector"}
          </h1>
          <p className="state-box__message">{error?.message ?? "The connector could not be loaded."}</p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button type="button" className="btn btn--primary" onClick={() => void load()}>
              Retry
            </button>
            <AppLink href="/connectors" className="btn">
              Back to Connectors
            </AppLink>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="stack">
      <div>
        {breadcrumb}
        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <h1 className="page-title">Edit {connector.metadata.name}</h1>
            <p className="page-subtitle">
              {connector.kind} in <span className="mono">{connector.metadata.namespace}</span>. Kind, name and
              namespace cannot change.
            </p>
          </div>
        </div>
      </div>
      <ConnectorForm
        mode="edit"
        initialConnector={connector}
        onSuccess={(updated) => router.push(connectorHref(updated.kind, updated.metadata.namespace, updated.metadata.name))}
      />
    </div>
  );
}
