"use client";

import { AppLink } from "@/components/app-link";
import { useAppRouter } from "@/components/use-app-router";
import { PlanForm } from "@/components/plan-form";

export default function NewPlanPage() {
  const router = useAppRouter();

  return (
    <div className="stack">
      <div>
        <nav className="breadcrumb" aria-label="Breadcrumb">
          <AppLink href="/">Status Board</AppLink>
          <span>/</span>
          <span>New HibernatePlan</span>
        </nav>
        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <h1 className="page-title">Create HibernatePlan</h1>
            <p className="page-subtitle">
              Configure schedule windows, execution strategy, and target connectors. Plans created
              here are marked as Hibernator-managed.
            </p>
          </div>
        </div>
      </div>

      <PlanForm
        mode="create"
        onSuccess={(created) => {
          router.push(
            `/plans/${encodeURIComponent(created.metadata.namespace)}/${encodeURIComponent(created.metadata.name)}`,
          );
        }}
      />
    </div>
  );
}
