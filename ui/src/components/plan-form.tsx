"use client";

import { useEffect, useMemo, useState, type FormEvent } from "react";
import Link from "next/link";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type BehaviorMode,
  type ConnectorKind,
  type ConnectorSummary,
  type CreatePlanRequest,
  type DayOfWeek,
  type Dependency,
  type ExecutionStrategyType,
  type HibernatePlan,
  type HibernatePlanSpec,
  type OffHourWindow,
  type ParsedApiError,
  type Stage,
  type Target,
} from "@/lib/api/types";
import { connectorSelectValue } from "@/lib/forms/connector-select";
import {
  MAX_RETRIES,
  MIN_RETRIES,
  parseRetries,
  validateScheduleWindow,
} from "@/lib/forms/validation";
import { downloadYamlFile, exportHibernatePlanYaml } from "@/lib/yaml/export";
import { formatGitOpsTool, OwnershipBadge } from "./ownership-badge";

const ALL_DAYS: DayOfWeek[] = ["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"];

const COMMON_TIMEZONES = [
  "UTC",
  "Asia/Jakarta",
  "Asia/Singapore",
  "Asia/Tokyo",
  "Europe/London",
  "Europe/Berlin",
  "America/New_York",
  "America/Chicago",
  "America/Los_Angeles",
];

const EXECUTOR_TYPES = [
  "eks",
  "rds",
  "ec2",
  "karpenter",
  "cloudsql",
  "gke",
  "workloadscaler",
];

interface LabelRow {
  key: string;
  value: string;
}

interface TargetDraft {
  name: string;
  type: string;
  connectorKind: ConnectorKind;
  connectorName: string;
  connectorNamespace: string;
  parametersJson: string;
}

interface StageDraft {
  name: string;
  parallel: boolean;
  maxConcurrency: string;
  targetsText: string;
}

export interface PlanFormProps {
  mode: "create" | "edit";
  initialPlan?: HibernatePlan;
  onSuccess?: (plan: HibernatePlan) => void;
  onDeleted?: () => void;
}

function toLabelRows(labels?: Record<string, string>): LabelRow[] {
  if (!labels) {
    return [];
  }
  return Object.entries(labels).map(([key, value]) => ({ key, value }));
}

function toTargetDrafts(targets?: Target[]): TargetDraft[] {
  if (!targets || targets.length === 0) {
    return [
      {
        name: "app-cluster",
        type: "eks",
        connectorKind: "CloudProvider",
        connectorName: "",
        connectorNamespace: "",
        parametersJson: "",
      },
    ];
  }
  return targets.map((t) => ({
    name: t.name,
    type: t.type,
    connectorKind: t.connectorRef.kind,
    connectorName: t.connectorRef.name,
    connectorNamespace: t.connectorRef.namespace ?? "",
    parametersJson:
      t.parameters && Object.keys(t.parameters).length > 0
        ? JSON.stringify(t.parameters, null, 2)
        : "",
  }));
}

function toStageDrafts(stages?: Stage[]): StageDraft[] {
  if (!stages || stages.length === 0) {
    return [
      {
        name: "stage-1",
        parallel: true,
        maxConcurrency: "",
        targetsText: "",
      },
    ];
  }
  return stages.map((s) => ({
    name: s.name,
    parallel: Boolean(s.parallel),
    maxConcurrency: s.maxConcurrency ? String(s.maxConcurrency) : "",
    targetsText: s.targets.join(", "),
  }));
}

export function PlanForm({ mode, initialPlan, onSuccess, onDeleted }: PlanFormProps) {
  const isEdit = mode === "edit";
  const ownership = initialPlan?.ownership;
  const isReadOnly = Boolean(isEdit && ownership && !ownership.editable);

  const [name, setName] = useState<string>(initialPlan?.metadata.name ?? "");
  const [namespace, setNamespace] = useState<string>(
    initialPlan?.metadata.namespace ?? "default",
  );
  const [labelRows, setLabelRows] = useState<LabelRow[]>(() =>
    toLabelRows(initialPlan?.metadata.labels),
  );

  const [timezone, setTimezone] = useState<string>(
    initialPlan?.spec.schedule.timezone ?? "UTC",
  );
  const [offHours, setOffHours] = useState<OffHourWindow[]>(
    () =>
      initialPlan?.spec.schedule.offHours.map((w) => ({
        start: w.start,
        end: w.end,
        daysOfWeek: [...w.daysOfWeek],
      })) ?? [
        {
          start: "20:00",
          end: "08:00",
          daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI"],
        },
      ],
  );

  const [strategyType, setStrategyType] = useState<ExecutionStrategyType>(
    initialPlan?.spec.execution.strategy.type ?? "Sequential",
  );
  const [maxConcurrency, setMaxConcurrency] = useState<string>(
    initialPlan?.spec.execution.strategy.maxConcurrency
      ? String(initialPlan.spec.execution.strategy.maxConcurrency)
      : "",
  );
  const [dependencies, setDependencies] = useState<Dependency[]>(
    () =>
      initialPlan?.spec.execution.strategy.dependencies?.map((d) => ({ ...d })) ?? [],
  );
  const [stages, setStages] = useState<StageDraft[]>(() =>
    toStageDrafts(initialPlan?.spec.execution.strategy.stages),
  );

  const [behaviorMode, setBehaviorMode] = useState<BehaviorMode>(
    initialPlan?.spec.behavior?.mode ?? "Strict",
  );
  const [retries, setRetries] = useState<string>(
    initialPlan?.spec.behavior?.retries !== undefined
      ? String(initialPlan.spec.behavior.retries)
      : "1",
  );
  const [suspend, setSuspend] = useState<boolean>(Boolean(initialPlan?.spec.suspend));

  const [targets, setTargets] = useState<TargetDraft[]>(() =>
    toTargetDrafts(initialPlan?.spec.targets),
  );

  const [connectors, setConnectors] = useState<ConnectorSummary[]>([]);
  const [connectorNotice, setConnectorNotice] = useState<string>("");

  const [submitting, setSubmitting] = useState<boolean>(false);
  const [deleting, setDeleting] = useState<boolean>(false);
  const [confirmDelete, setConfirmDelete] = useState<boolean>(false);
  const [validationError, setValidationError] = useState<string>("");
  const [apiError, setApiError] = useState<ParsedApiError | null>(null);
  const [showYaml, setShowYaml] = useState<boolean>(false);
  const [copyFeedback, setCopyFeedback] = useState<string>("");

  useEffect(() => {
    let active = true;
    const client = createBrowserApiClient();
    client
      .GET("/api/v1/connectors")
      .then(({ data, error, response }) => {
        if (!active) {
          return;
        }
        if (error || !data) {
          if (response.status === 403) {
            setConnectorNotice(
              "Connector list is restricted for your role. Enter connector names manually below.",
            );
          }
          return;
        }
        setConnectors(data.items ?? []);
      })
      .catch(() => {
        // Manual connector input fallback remains available.
      });
    return () => {
      active = false;
    };
  }, []);

  function buildLabelsMap(): Record<string, string> | undefined {
    const map: Record<string, string> = {};
    for (const row of labelRows) {
      const k = row.key.trim();
      if (k) {
        map[k] = row.value.trim();
      }
    }
    return Object.keys(map).length > 0 ? map : undefined;
  }

  function buildPayload(): { request?: CreatePlanRequest; error?: string } {
    const trimmedName = name.trim();
    const trimmedNamespace = namespace.trim();
    if (!trimmedName) {
      return { error: "Plan name is required." };
    }
    if (!trimmedNamespace) {
      return { error: "Namespace is required." };
    }
    if (!timezone.trim()) {
      return { error: "Schedule timezone is required." };
    }
    if (offHours.length === 0) {
      return { error: "At least one off-hours schedule window is required." };
    }
    for (let i = 0; i < offHours.length; i += 1) {
      const windowError = validateScheduleWindow(offHours[i], `Off-hours window #${i + 1}`);
      if (windowError) {
        return { error: windowError };
      }
    }

    if (targets.length === 0) {
      return { error: "At least one target is required." };
    }

    const builtTargets: Target[] = [];
    for (let i = 0; i < targets.length; i += 1) {
      const draft = targets[i];
      if (!draft.name.trim()) {
        return { error: `Target #${i + 1} requires a name.` };
      }
      if (!draft.type.trim()) {
        return { error: `Target "${draft.name}" requires an executor type.` };
      }
      if (!draft.connectorName.trim()) {
        return { error: `Target "${draft.name}" requires a connector name.` };
      }
      let parsedParams: Record<string, unknown> | undefined;
      if (draft.parametersJson.trim().length > 0) {
        try {
          const parsed: unknown = JSON.parse(draft.parametersJson);
          if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
            return { error: `Target "${draft.name}" parameters must be a JSON object.` };
          }
          parsedParams = parsed as Record<string, unknown>;
        } catch (err) {
          return {
            error: `Target "${draft.name}" has invalid JSON parameters: ${
              err instanceof Error ? err.message : "parse error"
            }`,
          };
        }
      }

      builtTargets.push({
        name: draft.name.trim(),
        type: draft.type.trim(),
        connectorRef: {
          kind: draft.connectorKind,
          name: draft.connectorName.trim(),
          ...(draft.connectorNamespace.trim()
            ? { namespace: draft.connectorNamespace.trim() }
            : {}),
        },
        ...(parsedParams ? { parameters: parsedParams } : {}),
      });
    }

    const parsedMaxConc = maxConcurrency.trim() ? Number(maxConcurrency) : undefined;
    if (
      parsedMaxConc !== undefined &&
      (!Number.isInteger(parsedMaxConc) || parsedMaxConc < 1)
    ) {
      return { error: "Max concurrency must be a positive integer." };
    }

    const { value: parsedRetries, error: retriesError } = parseRetries(retries);
    if (retriesError) {
      return { error: retriesError };
    }

    const strategy: HibernatePlanSpec["execution"]["strategy"] = {
      type: strategyType,
      ...(parsedMaxConc !== undefined ? { maxConcurrency: parsedMaxConc } : {}),
    };

    if (strategyType === "DAG") {
      const cleanedDeps = dependencies
        .map((d) => ({ from: d.from.trim(), to: d.to.trim() }))
        .filter((d) => d.from && d.to);
      strategy.dependencies = cleanedDeps;
    }

    if (strategyType === "Staged") {
      const builtStages: Stage[] = [];
      for (let i = 0; i < stages.length; i += 1) {
        const s = stages[i];
        const stageTargets = s.targetsText
          .split(",")
          .map((item) => item.trim())
          .filter(Boolean);
        if (!s.name.trim()) {
          return { error: `Stage #${i + 1} requires a name.` };
        }
        if (stageTargets.length === 0) {
          return { error: `Stage "${s.name}" requires at least one target name.` };
        }
        const stageMaxConc = s.maxConcurrency.trim() ? Number(s.maxConcurrency) : undefined;
        if (
          stageMaxConc !== undefined &&
          (!Number.isInteger(stageMaxConc) || stageMaxConc < 1)
        ) {
          return { error: `Stage "${s.name}" max concurrency must be a positive integer.` };
        }
        builtStages.push({
          name: s.name.trim(),
          parallel: s.parallel,
          ...(stageMaxConc !== undefined ? { maxConcurrency: stageMaxConc } : {}),
          targets: stageTargets,
        });
      }
      strategy.stages = builtStages;
    }

    const labels = buildLabelsMap();
    const spec: HibernatePlanSpec = {
      schedule: {
        timezone: timezone.trim(),
        offHours: offHours.map((w) => ({
          start: w.start.trim(),
          end: w.end.trim(),
          daysOfWeek: [...w.daysOfWeek],
        })),
      },
      execution: {
        strategy,
      },
      behavior: {
        mode: behaviorMode,
        ...(parsedRetries !== undefined ? { retries: parsedRetries } : {}),
      },
      ...(suspend ? { suspend: true } : {}),
      targets: builtTargets,
    };

    return {
      request: {
        metadata: {
          name: trimmedName,
          namespace: trimmedNamespace,
          ...(labels ? { labels } : {}),
        },
        spec,
      },
    };
  }

  const previewYaml = useMemo(() => {
    const built = buildPayload();
    if (built.request) {
      return exportHibernatePlanYaml(built.request);
    }
    return `# Fix validation issue to render full YAML:\n# ${built.error ?? "Incomplete form"}\n`;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    name,
    namespace,
    labelRows,
    timezone,
    offHours,
    strategyType,
    maxConcurrency,
    dependencies,
    stages,
    behaviorMode,
    retries,
    suspend,
    targets,
  ]);

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (isReadOnly) {
      return;
    }

    setValidationError("");
    setApiError(null);

    const built = buildPayload();
    if (!built.request) {
      setValidationError(built.error ?? "Please correct the highlighted fields.");
      return;
    }

    setSubmitting(true);
    try {
      const client = createBrowserApiClient();
      if (isEdit && initialPlan) {
        const { data, error, response } = await client.PUT("/api/v1/plans/{namespace}/{name}", {
          params: {
            path: {
              namespace: initialPlan.metadata.namespace,
              name: initialPlan.metadata.name,
            },
          },
          body: {
            // Annotations are omitted so the server keeps them (including
            // controller-owned ones); resourceVersion turns a concurrent edit into a 409.
            metadata: {
              // An empty map (not undefined) so removing every label row deletes them.
              labels: built.request.metadata.labels ?? {},
              resourceVersion: initialPlan.metadata.resourceVersion,
            },
            spec: built.request.spec,
          },
        });

        if (error || !data) {
          setApiError(parseApiError(error, response.status));
          return;
        }
        if (onSuccess) {
          onSuccess(data);
        } else if (typeof window !== "undefined") {
          window.location.assign(
            `/plans/${encodeURIComponent(data.metadata.namespace)}/${encodeURIComponent(data.metadata.name)}`,
          );
        }
      } else {
        const { data, error, response } = await client.POST("/api/v1/plans", {
          body: built.request,
        });
        if (error || !data) {
          setApiError(parseApiError(error, response.status));
          return;
        }
        if (onSuccess) {
          onSuccess(data);
        } else if (typeof window !== "undefined") {
          window.location.assign(
            `/plans/${encodeURIComponent(data.metadata.namespace)}/${encodeURIComponent(data.metadata.name)}`,
          );
        }
      }
    } catch {
      setApiError({
        status: 500,
        code: "network_error",
        message: "Failed to reach the API server. Please try again.",
      });
    } finally {
      setSubmitting(false);
    }
  }

  async function handleDelete() {
    if (!isEdit || !initialPlan || isReadOnly) {
      return;
    }
    setApiError(null);
    setDeleting(true);
    try {
      const client = createBrowserApiClient();
      const { error, response } = await client.DELETE("/api/v1/plans/{namespace}/{name}", {
        params: {
          path: {
            namespace: initialPlan.metadata.namespace,
            name: initialPlan.metadata.name,
          },
        },
      });
      if (error || !response.ok) {
        setApiError(parseApiError(error, response.status));
        return;
      }
      if (onDeleted) {
        onDeleted();
      } else if (typeof window !== "undefined") {
        window.location.assign("/");
      }
    } catch {
      setApiError({
        status: 500,
        code: "network_error",
        message: "Failed to delete HibernatePlan due to a network error.",
      });
    } finally {
      setDeleting(false);
      setConfirmDelete(false);
    }
  }

  async function handleCopyYaml() {
    try {
      await navigator.clipboard.writeText(previewYaml);
      setCopyFeedback("Copied YAML to clipboard.");
      window.setTimeout(() => setCopyFeedback(""), 2500);
    } catch {
      setCopyFeedback("Unable to access clipboard. Use Download YAML instead.");
    }
  }

  const targetNameOptions = targets.map((t) => t.name.trim()).filter(Boolean);

  return (
    <form className="stack" onSubmit={handleSubmit} noValidate>
      {isEdit && ownership ? (
        <div className="row" style={{ justifyContent: "space-between" }}>
          <OwnershipBadge ownership={ownership} showReference />
          <Link
            href={`/exceptions/new?namespace=${encodeURIComponent(namespace)}&plan=${encodeURIComponent(name)}`}
            className="btn btn--sm"
          >
            Create ScheduleException for this plan
          </Link>
        </div>
      ) : null}

      {isReadOnly && ownership ? (
        <div className="banner banner--warning" role="alert" data-gitops-readonly="true">
          <div className="stack" style={{ gap: "0.5rem" }}>
            <div>
              <strong>
                Read-only GitOps resource ({formatGitOpsTool(ownership.tool)}
                {ownership.reference ? `: ${ownership.reference}` : ""})
              </strong>
              <div>
                Direct edits and deletion are disabled to prevent GitOps drift.{" "}
                {ownership.reason ? `${ownership.reason} ` : ""}
                You can export updated YAML below for a pull request, or create a ScheduleException targeting this plan.
              </div>
            </div>
            <div className="actions">
              <Link
                href={`/exceptions/new?namespace=${encodeURIComponent(namespace)}&plan=${encodeURIComponent(name)}`}
                className="btn btn--primary btn--sm"
              >
                Create ScheduleException for this plan
              </Link>
            </div>
          </div>
        </div>
      ) : null}

      {apiError && apiError.status === 409 ? (
        <div className="banner banner--error" role="alert" data-conflict-error="true">
          <strong>409 Conflict: </strong>
          <span>{apiError.message}</span>
          {apiError.ownership ? (
            <div style={{ marginTop: "0.35rem" }}>
              Ownership: {formatGitOpsTool(apiError.ownership.tool)}
              {apiError.ownership.reference ? ` (${apiError.ownership.reference})` : ""}
              {apiError.ownership.reason ? `. ${apiError.ownership.reason}` : ""}
            </div>
          ) : null}
        </div>
      ) : null}

      {apiError && apiError.status !== 409 ? (
        <div className="banner banner--error" role="alert">
          <strong>Error ({apiError.status}): </strong>
          <span>{apiError.message}</span>
        </div>
      ) : null}

      {validationError ? (
        <div className="banner banner--error" role="alert">
          {validationError}
        </div>
      ) : null}

      {/* Metadata */}
      <section className="panel">
        <h2 className="section-title">Metadata</h2>
        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          <div className="grid-2">
            <label className="field">
              <span className="field__label">Plan Name</span>
              <input
                type="text"
                className="input"
                value={name}
                onChange={(e) => setName(e.target.value)}
                readOnly={isEdit}
                disabled={isEdit || isReadOnly}
                placeholder="e.g. staging-eu-west"
                required
              />
              {isEdit ? (
                <span className="field__hint">Kubernetes resource names are immutable after creation.</span>
              ) : null}
            </label>

            <label className="field">
              <span className="field__label">Namespace</span>
              <input
                type="text"
                className="input"
                value={namespace}
                onChange={(e) => setNamespace(e.target.value)}
                readOnly={isEdit}
                disabled={isEdit || isReadOnly}
                placeholder="default"
                required
              />
            </label>
          </div>

          <div className="stack" style={{ marginTop: "1rem", gap: "0.5rem" }}>
            <div className="row" style={{ justifyContent: "space-between" }}>
              <span className="field__label">Labels (optional, e.g. team, env)</span>
              <button
                type="button"
                className="btn btn--sm"
                onClick={() => setLabelRows((prev) => [...prev, { key: "", value: "" }])}
                disabled={isReadOnly}
              >
                Add Label
              </button>
            </div>
            {labelRows.map((row, idx) => (
              <div key={idx} className="row">
                <input
                  type="text"
                  className="input"
                  placeholder="Key (e.g. team)"
                  value={row.key}
                  onChange={(e) =>
                    setLabelRows((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, key: e.target.value } : item)),
                    )
                  }
                />
                <input
                  type="text"
                  className="input"
                  placeholder="Value (e.g. platform)"
                  value={row.value}
                  onChange={(e) =>
                    setLabelRows((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, value: e.target.value } : item)),
                    )
                  }
                />
                <button
                  type="button"
                  className="btn btn--sm"
                  onClick={() => setLabelRows((prev) => prev.filter((_, i) => i !== idx))}
                >
                  Remove
                </button>
              </div>
            ))}
          </div>
        </fieldset>
      </section>

      {/* Schedule */}
      <section className="panel">
        <div className="panel__header">
          <h2 className="section-title" style={{ margin: 0 }}>
            Off-Hours Schedule
          </h2>
          <button
            type="button"
            className="btn btn--sm"
            disabled={isReadOnly}
            onClick={() =>
              setOffHours((prev) => [
                ...prev,
                { start: "00:00", end: "23:59", daysOfWeek: ["SAT", "SUN"] },
              ])
            }
          >
            Add Window
          </button>
        </div>

        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          <div className="grid-2" style={{ marginBottom: "1rem" }}>
            <label className="field">
              <span className="field__label">IANA Timezone</span>
              <input
                type="text"
                className="input"
                list="hibernator-timezone-options"
                value={timezone}
                onChange={(e) => setTimezone(e.target.value)}
                placeholder="UTC"
                required
              />
              <datalist id="hibernator-timezone-options">
                {COMMON_TIMEZONES.map((tz) => (
                  <option key={tz} value={tz} />
                ))}
              </datalist>
            </label>
          </div>

          <div className="stack">
            {offHours.map((win, idx) => (
              <div
                key={idx}
                style={{
                  border: "1px solid var(--border-subtle)",
                  borderRadius: "var(--radius-sm)",
                  padding: "0.75rem",
                }}
              >
                <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.6rem" }}>
                  <strong style={{ fontSize: "0.85rem" }}>Off-Hours Window #{idx + 1}</strong>
                  {offHours.length > 1 ? (
                    <button
                      type="button"
                      className="btn btn--sm"
                      onClick={() => setOffHours((prev) => prev.filter((_, i) => i !== idx))}
                    >
                      Remove
                    </button>
                  ) : null}
                </div>

                <div className="grid-2" style={{ marginBottom: "0.65rem" }}>
                  <label className="field">
                    <span className="field__label">Hibernate Start (HH:MM)</span>
                    <input
                      type="text"
                      className="input"
                      value={win.start}
                      onChange={(e) =>
                        setOffHours((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, start: e.target.value } : item)),
                        )
                      }
                      placeholder="20:00"
                    />
                  </label>
                  <label className="field">
                    <span className="field__label">WakeUp End (HH:MM)</span>
                    <input
                      type="text"
                      className="input"
                      value={win.end}
                      onChange={(e) =>
                        setOffHours((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, end: e.target.value } : item)),
                        )
                      }
                      placeholder="08:00"
                    />
                  </label>
                </div>

                <div className="field">
                  <span className="field__label">Days of Week</span>
                  <div className="row" style={{ gap: "0.35rem" }}>
                    {ALL_DAYS.map((day) => {
                      const active = win.daysOfWeek.includes(day);
                      return (
                        <button
                          key={day}
                          type="button"
                          className={`btn btn--sm${active ? " btn--active" : ""}`}
                          aria-pressed={active}
                          onClick={() =>
                            setOffHours((prev) =>
                              prev.map((item, i) => {
                                if (i !== idx) {
                                  return item;
                                }
                                const nextDays = active
                                  ? item.daysOfWeek.filter((d) => d !== day)
                                  : ALL_DAYS.filter(
                                      (d) => d === day || item.daysOfWeek.includes(d),
                                    );
                                return { ...item, daysOfWeek: nextDays };
                              }),
                            )
                          }
                        >
                          {day}
                        </button>
                      );
                    })}
                  </div>
                </div>
              </div>
            ))}
          </div>
        </fieldset>
      </section>

      {/* Execution & Behavior */}
      <section className="panel">
        <h2 className="section-title">Execution Strategy & Behavior</h2>
        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          <div className="grid-2">
            <label className="field">
              <span className="field__label">Strategy Type</span>
              <select
                className="select"
                value={strategyType}
                onChange={(e) => setStrategyType(e.target.value as ExecutionStrategyType)}
              >
                <option value="Sequential">Sequential</option>
                <option value="Parallel">Parallel</option>
                <option value="DAG">DAG (Dependency Graph)</option>
                <option value="Staged">Staged</option>
              </select>
            </label>

            <label className="field">
              <span className="field__label">Max Concurrency (optional)</span>
              <input
                type="number"
                min={1}
                className="input"
                value={maxConcurrency}
                onChange={(e) => setMaxConcurrency(e.target.value)}
                placeholder="Unlimited"
              />
            </label>

            <label className="field">
              <span className="field__label">Failure Behavior Mode</span>
              <select
                className="select"
                value={behaviorMode}
                onChange={(e) => setBehaviorMode(e.target.value as BehaviorMode)}
              >
                <option value="Strict">Strict (halt on target error)</option>
                <option value="BestEffort">BestEffort (continue remaining targets)</option>
              </select>
            </label>

            <label className="field">
              <span className="field__label">Retries</span>
              <input
                type="number"
                min={MIN_RETRIES}
                max={MAX_RETRIES}
                className="input"
                value={retries}
                onChange={(e) => setRetries(e.target.value)}
              />
            </label>
          </div>

          <label className="row" style={{ marginTop: "0.85rem", cursor: "pointer" }}>
            <input
              type="checkbox"
              checked={suspend}
              onChange={(e) => setSuspend(e.target.checked)}
            />
            <span>Suspend plan schedule evaluation</span>
          </label>

          {strategyType === "DAG" ? (
            <div className="stack" style={{ marginTop: "1rem", gap: "0.5rem" }}>
              <div className="row" style={{ justifyContent: "space-between" }}>
                <span className="field__label">DAG Dependencies (from runs before to)</span>
                <button
                  type="button"
                  className="btn btn--sm"
                  onClick={() =>
                    setDependencies((prev) => [
                      ...prev,
                      {
                        from: targetNameOptions[0] ?? "",
                        to: targetNameOptions[1] ?? "",
                      },
                    ])
                  }
                >
                  Add Dependency
                </button>
              </div>
              {dependencies.length === 0 ? (
                <p className="field__hint" style={{ margin: 0 }}>
                  No dependencies defined. Independent targets will execute in Level 1.
                </p>
              ) : (
                dependencies.map((dep, idx) => (
                  <div key={idx} className="row">
                    <input
                      type="text"
                      className="input"
                      placeholder="From target"
                      value={dep.from}
                      onChange={(e) =>
                        setDependencies((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, from: e.target.value } : item)),
                        )
                      }
                    />
                    <span className="muted">before</span>
                    <input
                      type="text"
                      className="input"
                      placeholder="To target"
                      value={dep.to}
                      onChange={(e) =>
                        setDependencies((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, to: e.target.value } : item)),
                        )
                      }
                    />
                    <button
                      type="button"
                      className="btn btn--sm"
                      onClick={() => setDependencies((prev) => prev.filter((_, i) => i !== idx))}
                    >
                      Remove
                    </button>
                  </div>
                ))
              )}
            </div>
          ) : null}

          {strategyType === "Staged" ? (
            <div className="stack" style={{ marginTop: "1rem", gap: "0.65rem" }}>
              <div className="row" style={{ justifyContent: "space-between" }}>
                <span className="field__label">Execution Stages</span>
                <button
                  type="button"
                  className="btn btn--sm"
                  onClick={() =>
                    setStages((prev) => [
                      ...prev,
                      {
                        name: `stage-${prev.length + 1}`,
                        parallel: true,
                        maxConcurrency: "",
                        targetsText: "",
                      },
                    ])
                  }
                >
                  Add Stage
                </button>
              </div>
              {stages.map((stage, idx) => (
                <div
                  key={idx}
                  style={{
                    border: "1px solid var(--border-subtle)",
                    borderRadius: "var(--radius-sm)",
                    padding: "0.75rem",
                  }}
                >
                  <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.5rem" }}>
                    <strong style={{ fontSize: "0.85rem" }}>Stage #{idx + 1}</strong>
                    {stages.length > 1 ? (
                      <button
                        type="button"
                        className="btn btn--sm"
                        onClick={() => setStages((prev) => prev.filter((_, i) => i !== idx))}
                      >
                        Remove
                      </button>
                    ) : null}
                  </div>
                  <div className="grid-2">
                    <label className="field">
                      <span className="field__label">Stage Name</span>
                      <input
                        type="text"
                        className="input"
                        value={stage.name}
                        onChange={(e) =>
                          setStages((prev) =>
                            prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                          )
                        }
                      />
                    </label>
                    <label className="field">
                      <span className="field__label">Targets (comma-separated names)</span>
                      <input
                        type="text"
                        className="input"
                        value={stage.targetsText}
                        onChange={(e) =>
                          setStages((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, targetsText: e.target.value } : item,
                            ),
                          )
                        }
                        placeholder={targetNameOptions.join(", ") || "app-cluster, app-db"}
                      />
                    </label>
                    <label className="field">
                      <span className="field__label">Stage Max Concurrency</span>
                      <input
                        type="number"
                        min={1}
                        className="input"
                        value={stage.maxConcurrency}
                        onChange={(e) =>
                          setStages((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, maxConcurrency: e.target.value } : item,
                            ),
                          )
                        }
                        placeholder="Default"
                      />
                    </label>
                    <label className="row" style={{ alignSelf: "end", paddingBottom: "0.45rem" }}>
                      <input
                        type="checkbox"
                        checked={stage.parallel}
                        onChange={(e) =>
                          setStages((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, parallel: e.target.checked } : item,
                            ),
                          )
                        }
                      />
                      <span>Execute stage targets in parallel</span>
                    </label>
                  </div>
                </div>
              ))}
            </div>
          ) : null}
        </fieldset>
      </section>

      {/* Targets */}
      <section className="panel">
        <div className="panel__header">
          <div>
            <h2 className="section-title" style={{ margin: 0 }}>
              Targets
            </h2>
            {connectorNotice ? (
              <p className="field__hint" style={{ margin: "0.2rem 0 0" }}>
                {connectorNotice}
              </p>
            ) : null}
          </div>
          <button
            type="button"
            className="btn btn--sm"
            disabled={isReadOnly}
            onClick={() =>
              setTargets((prev) => [
                ...prev,
                {
                  name: "",
                  type: "eks",
                  connectorKind: "CloudProvider",
                  connectorName: "",
                  connectorNamespace: "",
                  parametersJson: "",
                },
              ])
            }
          >
            Add Target
          </button>
        </div>

        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          <div className="stack">
            {targets.map((target, idx) => {
              const matchingConnectors = connectors.filter((c) => c.kind === target.connectorKind);

              return (
                <div
                  key={idx}
                  style={{
                    border: "1px solid var(--border-subtle)",
                    borderRadius: "var(--radius-sm)",
                    padding: "0.85rem",
                  }}
                >
                  <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.6rem" }}>
                    <strong style={{ fontSize: "0.85rem" }}>
                      Target #{idx + 1}
                      {target.name ? `: ${target.name}` : ""}
                    </strong>
                    {targets.length > 1 ? (
                      <button
                        type="button"
                        className="btn btn--sm"
                        onClick={() => setTargets((prev) => prev.filter((_, i) => i !== idx))}
                      >
                        Remove Target
                      </button>
                    ) : null}
                  </div>

                  <div className="grid-2">
                    <label className="field">
                      <span className="field__label">Target Name</span>
                      <input
                        type="text"
                        className="input"
                        value={target.name}
                        onChange={(e) =>
                          setTargets((prev) =>
                            prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                          )
                        }
                        placeholder="e.g. primary-db"
                      />
                    </label>

                    <label className="field">
                      <span className="field__label">Executor Type</span>
                      <input
                        type="text"
                        className="input"
                        list="hibernator-executor-types"
                        value={target.type}
                        onChange={(e) =>
                          setTargets((prev) =>
                            prev.map((item, i) => (i === idx ? { ...item, type: e.target.value } : item)),
                          )
                        }
                        placeholder="eks, rds, ec2, karpenter..."
                      />
                    </label>

                    <label className="field">
                      <span className="field__label">Connector Kind</span>
                      <select
                        className="select"
                        value={target.connectorKind}
                        onChange={(e) =>
                          setTargets((prev) =>
                            prev.map((item, i) =>
                              i === idx
                                ? { ...item, connectorKind: e.target.value as ConnectorKind }
                                : item,
                            ),
                          )
                        }
                      >
                        <option value="CloudProvider">CloudProvider</option>
                        <option value="K8SCluster">K8SCluster</option>
                      </select>
                    </label>

                    {matchingConnectors.length > 0 ? (
                      <label className="field">
                        <span className="field__label">Select Available Connector</span>
                        <select
                          className="select"
                          value={connectorSelectValue(
                            matchingConnectors,
                            target.connectorName,
                            target.connectorNamespace,
                            namespace,
                          )}
                          onChange={(e) => {
                            const selected = matchingConnectors.find(
                              (c) => `${c.namespace}/${c.name}` === e.target.value,
                            );
                            if (selected) {
                              setTargets((prev) =>
                                prev.map((item, i) =>
                                  i === idx
                                    ? {
                                        ...item,
                                        connectorName: selected.name,
                                        connectorNamespace: selected.namespace,
                                      }
                                    : item,
                                ),
                              );
                            }
                          }}
                        >
                          <option value="">Choose a connector or type manually below...</option>
                          {matchingConnectors.map((c) => (
                            <option
                              key={`${c.kind}:${c.namespace}/${c.name}`}
                              value={`${c.namespace}/${c.name}`}
                            >
                              {c.namespace}/{c.name} ({c.ready ? "Ready" : "Not Ready"})
                            </option>
                          ))}
                        </select>
                      </label>
                    ) : null}

                    <label className="field">
                      <span className="field__label">Connector Name</span>
                      <input
                        type="text"
                        className="input"
                        value={target.connectorName}
                        onChange={(e) =>
                          setTargets((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, connectorName: e.target.value } : item,
                            ),
                          )
                        }
                        placeholder="e.g. aws-staging"
                      />
                    </label>

                    <label className="field">
                      <span className="field__label">Connector Namespace (optional)</span>
                      <input
                        type="text"
                        className="input"
                        value={target.connectorNamespace}
                        onChange={(e) =>
                          setTargets((prev) =>
                            prev.map((item, i) =>
                              i === idx
                                ? { ...item, connectorNamespace: e.target.value }
                                : item,
                            ),
                          )
                        }
                        placeholder="Defaults to plan namespace"
                      />
                    </label>
                  </div>

                  <label className="field" style={{ marginTop: "0.7rem" }}>
                    <span className="field__label">Parameters (optional JSON object)</span>
                    <textarea
                      className="textarea mono"
                      value={target.parametersJson}
                      onChange={(e) =>
                        setTargets((prev) =>
                          prev.map((item, i) =>
                            i === idx ? { ...item, parametersJson: e.target.value } : item,
                          ),
                        )
                      }
                      placeholder='{"clusterName": "staging-eks", "nodeGroups": [{"name": "workers"}]}'
                    />
                  </label>
                </div>
              );
            })}
          </div>
          <datalist id="hibernator-executor-types">
            {EXECUTOR_TYPES.map((t) => (
              <option key={t} value={t} />
            ))}
          </datalist>
        </fieldset>
      </section>

      {/* YAML Export Preview */}
      <section className="panel">
        <div className="panel__header" style={{ marginBottom: showYaml ? "0.75rem" : 0 }}>
          <div>
            <h2 className="section-title" style={{ margin: 0 }}>
              GitOps YAML Export
            </h2>
            <p className="field__hint" style={{ margin: "0.2rem 0 0" }}>
              Generate a clean Kubernetes HibernatePlan manifest from the form fields above.
            </p>
          </div>
          <div className="actions">
            <button
              type="button"
              className="btn btn--sm"
              onClick={() => setShowYaml((prev) => !prev)}
            >
              {showYaml ? "Hide YAML Preview" : "Preview YAML"}
            </button>
            <button type="button" className="btn btn--sm" onClick={handleCopyYaml}>
              Copy YAML
            </button>
            <button
              type="button"
              className="btn btn--sm"
              onClick={() =>
                downloadYamlFile(`${name.trim() || "hibernate-plan"}.yaml`, previewYaml)
              }
            >
              Download YAML
            </button>
          </div>
        </div>
        {copyFeedback ? (
          <div className="field__hint" style={{ marginBottom: "0.5rem" }}>
            {copyFeedback}
          </div>
        ) : null}
        {showYaml ? (
          <pre className="yaml-block">
            <code>{previewYaml}</code>
          </pre>
        ) : null}
      </section>

      {/* Form Actions */}
      <div className="row" style={{ justifyContent: "space-between" }}>
        <div className="actions">
          <button
            type="submit"
            className="btn btn--primary"
            disabled={isReadOnly || submitting}
          >
            {submitting
              ? isEdit
                ? "Saving Changes..."
                : "Creating Plan..."
              : isEdit
                ? "Save HibernatePlan"
                : "Create HibernatePlan"}
          </button>
          <Link
            href={
              isEdit && initialPlan
                ? `/plans/${encodeURIComponent(initialPlan.metadata.namespace)}/${encodeURIComponent(initialPlan.metadata.name)}`
                : "/"
            }
            className="btn"
          >
            Cancel
          </Link>
        </div>

        {isEdit ? (
          <div className="actions">
            {confirmDelete ? (
              <>
                <span className="field__hint">Confirm permanent deletion?</span>
                <button
                  type="button"
                  className="btn btn--danger btn--sm"
                  disabled={isReadOnly || deleting}
                  onClick={handleDelete}
                >
                  {deleting ? "Deleting..." : "Yes, Delete Plan"}
                </button>
                <button
                  type="button"
                  className="btn btn--sm"
                  onClick={() => setConfirmDelete(false)}
                  disabled={deleting}
                >
                  Keep Plan
                </button>
              </>
            ) : (
              <button
                type="button"
                className="btn btn--danger"
                disabled={isReadOnly || deleting}
                onClick={() => setConfirmDelete(true)}
              >
                Delete Plan
              </button>
            )}
          </div>
        ) : null}
      </div>
    </form>
  );
}
