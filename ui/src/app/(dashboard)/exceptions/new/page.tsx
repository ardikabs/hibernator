"use client";

import { Suspense } from "react";
import { AppLink } from "@/components/app-link";
import { useSearchParams } from "next/navigation";
import { useAppRouter } from "@/components/use-app-router";
import { ExceptionForm } from "@/components/exception-form";
import { DEFAULT_NAMESPACE } from "@/lib/forms/defaults";

function NewExceptionContent() {
  const router = useAppRouter();
  const searchParams = useSearchParams();
  const defaultPlanName = searchParams.get("plan") ?? "";
  const defaultNamespace = searchParams.get("namespace") ?? DEFAULT_NAMESPACE;

  return (
    <div className="stack">
      <div>
        <nav className="breadcrumb" aria-label="Breadcrumb">
          <AppLink href="/exceptions">ScheduleExceptions</AppLink>
          <span>/</span>
          <span>New ScheduleException</span>
        </nav>
        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <h1 className="page-title">Create ScheduleException</h1>
            <p className="page-subtitle">
              Temporarily suspend, extend, or replace a HibernatePlan schedule without editing the
              base plan manifest.
            </p>
          </div>
        </div>
      </div>

      <ExceptionForm
        mode="create"
        defaultPlanName={defaultPlanName}
        defaultNamespace={defaultNamespace}
        onSuccess={() => {
          router.push("/exceptions");
        }}
      />
    </div>
  );
}

export default function NewExceptionPage() {
  return (
    <Suspense
      fallback={
        <div className="state-box" role="status">
          <h1 className="state-box__title">Loading exception form...</h1>
          <p className="state-box__message">Preparing ScheduleException editor.</p>
        </div>
      }
    >
      <NewExceptionContent />
    </Suspense>
  );
}
