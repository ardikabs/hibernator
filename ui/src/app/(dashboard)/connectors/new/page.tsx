"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense } from "react";
import { ConnectorForm } from "@/components/connector-form";
import { connectorHref } from "@/lib/views/connectors";

function NewConnector() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const namespace = searchParams?.get("namespace") ?? undefined;

  return (
    <ConnectorForm
      mode="create"
      defaultNamespace={namespace}
      onSuccess={(created) => {
        router.push(connectorHref(created.kind, created.metadata.namespace, created.metadata.name));
      }}
    />
  );
}

export default function NewConnectorPage() {
  return (
    <div className="stack">
      <div>
        <nav className="breadcrumb" aria-label="Breadcrumb">
          <Link href="/connectors">Connectors</Link>
          <span>/</span>
          <span>New connector</span>
        </nav>
        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <h1 className="page-title">New connector</h1>
            <p className="page-subtitle">
              Tell Hibernator how to reach an AWS account or a Kubernetes cluster. Credentials stay in
              Kubernetes Secrets: the console only stores their names.
            </p>
          </div>
        </div>
      </div>
      <Suspense fallback={null}>
        <NewConnector />
      </Suspense>
    </div>
  );
}
