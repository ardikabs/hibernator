"use client";

import { useCallback, useEffect, useState } from "react";
import { AppLink } from "@/components/app-link";
import { useParams } from "next/navigation";
import { useAppRouter } from "@/components/use-app-router";
import { createBrowserApiClient } from "@/lib/api/client";
import { parseApiError, type ParsedApiError, type ScheduleException } from "@/lib/api/types";
import { ExceptionForm } from "@/components/exception-form";

function decodeParam(value: string | string[] | undefined): string {
  const raw = Array.isArray(value) ? value[0] ?? "" : value ?? "";
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

export default function EditExceptionPage() {
  const params = useParams<{ namespace: string; name: string }>();
  const router = useAppRouter();
  const namespace = decodeParam(params?.namespace);
  const name = decodeParam(params?.name);

  const [exception, setException] = useState<ScheduleException | null>(null);
  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<ParsedApiError | null>(null);

  const loadException = useCallback(async () => {
    if (!namespace || !name) {
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const client = createBrowserApiClient();
      const { data, error: apiErr, response } = await client.GET(
        "/api/v1/exceptions/{namespace}/{name}",
        {
          params: { path: { namespace, name } },
        },
      );
      if (apiErr || !data) {
        setException(null);
        setError(parseApiError(apiErr, response.status));
        return;
      }
      setException(data);
    } catch {
      setException(null);
      setError({
        status: 500,
        code: "network_error",
        message: "Unable to load ScheduleException from the API server.",
      });
    } finally {
      setLoading(false);
    }
  }, [namespace, name]);

  useEffect(() => {
    void loadException();
  }, [loadException]);

  if (loading) {
    return (
      <div className="state-box" role="status">
        <h1 className="state-box__title">Loading ScheduleException...</h1>
        <p className="state-box__message">
          Fetching current configuration for {namespace}/{name}.
        </p>
      </div>
    );
  }

  if (error || !exception) {
    const isNotFound = error?.status === 404;
    return (
      <div className="stack">
        <nav className="breadcrumb" aria-label="Breadcrumb">
          <AppLink href="/exceptions">ScheduleExceptions</AppLink>
          <span>/</span>
          <span>
            {namespace}/{name}
          </span>
        </nav>
        <div className="state-box" role="alert">
          <h1 className="state-box__title">
            {isNotFound ? "ScheduleException not found" : "Unable to load ScheduleException"}
          </h1>
          <p className="state-box__message">
            {error?.message ?? "The requested ScheduleException could not be loaded."}
          </p>
          <div className="actions" style={{ justifyContent: "center" }}>
            <button type="button" className="btn btn--primary" onClick={() => void loadException()}>
              Retry
            </button>
            <AppLink href="/exceptions" className="btn">
              Back to ScheduleExceptions
            </AppLink>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="stack">
      <div>
        <nav className="breadcrumb" aria-label="Breadcrumb">
          <AppLink href="/exceptions">ScheduleExceptions</AppLink>
          <span>/</span>
          <span>
            {exception.metadata.namespace}/{exception.metadata.name}
          </span>
          <span>/</span>
          <span>Edit</span>
        </nav>
        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <h1 className="page-title">Edit {exception.metadata.name}</h1>
            <p className="page-subtitle">
              Namespace <span className="mono">{exception.metadata.namespace}</span>, targeting plan{" "}
              <span className="mono">{exception.spec.planRef.name}</span>
            </p>
          </div>
        </div>
      </div>

      <ExceptionForm
        mode="edit"
        initialException={exception}
        onSuccess={() => {
          router.push("/exceptions");
        }}
        onDeleted={() => {
          router.push("/exceptions");
        }}
      />
    </div>
  );
}
