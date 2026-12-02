"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { createBrowserApiClient } from "@/lib/api/client";
import { parseApiError, type HibernatePlan, type ParsedApiError } from "@/lib/api/types";
import { PlanForm } from "@/components/plan-form";

function decodeParam(value: string | string[] | undefined): string {
  const raw = Array.isArray(value) ? value[0] ?? "" : value ?? "";
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

export default function EditPlanPage() {
  const params = useParams<{ namespace: string; name: string }>();
  const router = useRouter();
  const namespace = decodeParam(params?.namespace);
  const name = decodeParam(params?.name);

  const [plan, setPlan] = useState<HibernatePlan | null>(null);
  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<ParsedApiError | null>(null);

  const loadPlan = useCallback(async () => {
    if (!namespace || !name) {
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const client = createBrowserApiClient();
      const { data, error: apiErr, response } = await client.GET(
        "/api/v1/plans/{namespace}/{name}",
        {
          params: { path: { namespace, name } },
        },
      );
      if (apiErr || !data) {
        setPlan(null);
        setError(parseApiError(apiErr, response.status));
        return;
      }
      setPlan(data);
    } catch {
      setPlan(null);
      setError({
        status: 500,
        code: "network_error",
        message: "Unable to load HibernatePlan from the API server.",
      });
    } finally {
      setLoading(false);
    }
  }, [namespace, name]);

  useEffect(() => {
    void loadPlan();
  }, [loadPlan]);

  const detailHref = `/plans/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`;

  if (loading) {
    return (
      <div className="state-box" role="status">
        <h1 className="state-box__title">Loading HibernatePlan...</h1>
        <p className="state-box__message">
          Fetching current configuration for {namespace}/{name}.
        </p>
      </div>
    );
  }

  if (error || !plan) {
    const isNotFound = error?.status === 404;
    return (
      <div className="stack">
        <nav className="breadcrumb" aria-label="Breadcrumb">
          <Link href="/">Status Board</Link>
          <span>/</span>
          <Link href={detailHref}>
            {namespace}/{name}
          </Link>
          <span>/</span>
          <span>Edit</span>
        </nav>
        <div className="state-box" role="alert">
          <h1 className="state-box__title">
            {isNotFound ? "HibernatePlan not found" : "Unable to load HibernatePlan"}
          </h1>
          <p className="state-box__message">
            {error?.message ?? "The requested HibernatePlan could not be loaded."}
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button type="button" className="btn btn--primary" onClick={() => void loadPlan()}>
              Retry
            </button>
            <Link href="/" className="btn">
              Back to Status Board
            </Link>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="stack">
      <div>
        <nav className="breadcrumb" aria-label="Breadcrumb">
          <Link href="/">Status Board</Link>
          <span>/</span>
          <Link href={detailHref}>
            {plan.metadata.namespace}/{plan.metadata.name}
          </Link>
          <span>/</span>
          <span>Edit</span>
        </nav>
        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <h1 className="page-title">Edit {plan.metadata.name}</h1>
            <p className="page-subtitle">
              Namespace <span className="mono">{plan.metadata.namespace}</span>
            </p>
          </div>
        </div>
      </div>

      <PlanForm
        mode="edit"
        initialPlan={plan}
        onSuccess={(updated) => {
          router.push(
            `/plans/${encodeURIComponent(updated.metadata.namespace)}/${encodeURIComponent(updated.metadata.name)}`,
          );
        }}
        onDeleted={() => {
          router.push("/");
        }}
      />
    </div>
  );
}
