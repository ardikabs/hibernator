"use client";

import { useEffect, useMemo, useState, type FormEvent } from "react";
import Link from "next/link";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type CreateExceptionRequest,
  type DayOfWeek,
  type ExceptionType,
  type ExecutionOverride,
  type HibernatePlan,
  type OffHourWindow,
  type ParsedApiError,
  type ScheduleException,
  type ScheduleExceptionSpec,
  type TargetOverride,
} from "@/lib/api/types";
import { datetimeLocalToRfc3339, isoToDatetimeLocal } from "@/lib/forms/datetime";
import { leadTimeApplies, resolveLeadTime, validateScheduleWindow } from "@/lib/forms/validation";
import { downloadYamlFile, exportScheduleExceptionYaml } from "@/lib/yaml/export";
import { formatGitOpsTool, OwnershipBadge } from "./ownership-badge";

const ALL_DAYS: DayOfWeek[] = ["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"];

interface TargetOverrideDraft {
  targetName: string;
  disabled: boolean;
  parametersJson: string;
}

export interface ExceptionFormProps {
  mode: "create" | "edit";
  initialException?: ScheduleException;
  defaultPlanName?: string;
  defaultNamespace?: string;
  onSuccess?: (exception: ScheduleException) => void;
  onDeleted?: () => void;
}

function defaultStartLocal(): string {
  const now = new Date();
  now.setUTCMinutes(0, 0, 0);
  return isoToDatetimeLocal(now.toISOString());
}

function defaultEndLocal(): string {
  const end = new Date(Date.now() + 24 * 3600 * 1000);
  end.setUTCMinutes(0, 0, 0);
  return isoToDatetimeLocal(end.toISOString());
}

function toTargetOverrideDrafts(overrides?: TargetOverride[]): TargetOverrideDraft[] {
  if (!overrides || overrides.length === 0) {
    return [];
  }
  return overrides.map((ov) => ({
    targetName: ov.targetName,
    disabled: Boolean(ov.disabled),
    parametersJson:
      ov.parameters && Object.keys(ov.parameters).length > 0
        ? JSON.stringify(ov.parameters, null, 2)
        : "",
  }));
}

/**
 * Carries an executionOverride the form cannot edit into the outgoing spec, so
 * saving does not erase it. Suspend exceptions drop it because the admission
 * webhook rejects executionOverride on that type.
 */
export function withExecutionOverride(
  spec: ScheduleExceptionSpec,
  executionOverride: ExecutionOverride | undefined,
): ScheduleExceptionSpec {
  if (!executionOverride || spec.type === "suspend") {
    return spec;
  }
  return { ...spec, executionOverride };
}

export function ExceptionForm({
  mode,
  initialException,
  defaultPlanName = "",
  defaultNamespace = "default",
  onSuccess,
  onDeleted,
}: ExceptionFormProps) {
  const isEdit = mode === "edit";
  const ownership = initialException?.ownership;
  const isReadOnly = Boolean(isEdit && ownership && !ownership.editable);

  const [name, setName] = useState<string>(initialException?.metadata.name ?? "");
  const [namespace, setNamespace] = useState<string>(
    initialException?.metadata.namespace ?? defaultNamespace,
  );

  const [planName, setPlanName] = useState<string>(
    initialException?.spec.planRef.name ?? defaultPlanName,
  );
  const [planNamespace, setPlanNamespace] = useState<string>(
    initialException?.spec.planRef.namespace ?? defaultNamespace,
  );

  const [exceptionType, setExceptionType] = useState<ExceptionType>(
    initialException?.spec.type ?? "suspend",
  );
  const [validFrom, setValidFrom] = useState<string>(() =>
    initialException?.spec.validFrom
      ? isoToDatetimeLocal(initialException.spec.validFrom)
      : defaultStartLocal(),
  );
  const [validUntil, setValidUntil] = useState<string>(() =>
    initialException?.spec.validUntil
      ? isoToDatetimeLocal(initialException.spec.validUntil)
      : defaultEndLocal(),
  );
  const [leadTime, setLeadTime] = useState<string>(initialException?.spec.leadTime ?? "");

  const [windows, setWindows] = useState<OffHourWindow[]>(
    () =>
      initialException?.spec.windows.map((w) => ({
        start: w.start,
        end: w.end,
        daysOfWeek: [...w.daysOfWeek],
      })) ?? [
        {
          start: "00:00",
          end: "23:59",
          daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI"],
        },
      ],
  );

  const [targetOverrides, setTargetOverrides] = useState<TargetOverrideDraft[]>(() =>
    toTargetOverrideDrafts(initialException?.spec.targetOverrides),
  );

  const executionOverride = initialException?.spec.executionOverride;
  const dropsExecutionOverride = Boolean(executionOverride) && exceptionType === "suspend";
  const leadTimeEnabled = leadTimeApplies(exceptionType);

  const [availablePlans, setAvailablePlans] = useState<HibernatePlan[]>([]);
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
      .GET("/api/v1/plans")
      .then(({ data, error }) => {
        if (!active || error || !data) {
          return;
        }
        setAvailablePlans(data.items ?? []);
      })
      .catch(() => {
        // Manual planRef input remains available.
      });
    return () => {
      active = false;
    };
  }, []);

  function buildPayload(): { request?: CreateExceptionRequest; error?: string } {
    const trimmedName = name.trim();
    const trimmedNamespace = namespace.trim();
    const trimmedPlanName = planName.trim();
    const trimmedPlanNamespace = planNamespace.trim();

    if (!trimmedName) {
      return { error: "Exception name is required." };
    }
    if (!trimmedNamespace) {
      return { error: "Namespace is required." };
    }
    if (!trimmedPlanName) {
      return { error: "Target HibernatePlan name is required." };
    }
    if (!validFrom.trim() || !validUntil.trim()) {
      return { error: "Both validFrom and validUntil timestamps are required." };
    }

    const rfcFrom = datetimeLocalToRfc3339(validFrom);
    const rfcUntil = datetimeLocalToRfc3339(validUntil);
    const fromMs = Date.parse(rfcFrom);
    const untilMs = Date.parse(rfcUntil);
    if (Number.isNaN(fromMs) || Number.isNaN(untilMs)) {
      return { error: "validFrom and validUntil must be valid date-time values." };
    }
    if (untilMs <= fromMs) {
      return { error: "validUntil must be after validFrom." };
    }

    if (windows.length === 0) {
      return { error: "At least one exception window is required." };
    }
    for (let i = 0; i < windows.length; i += 1) {
      const windowError = validateScheduleWindow(windows[i], `Window #${i + 1}`);
      if (windowError) {
        return { error: windowError };
      }
    }

    const resolvedLeadTime = resolveLeadTime(exceptionType, leadTime);
    if (resolvedLeadTime.error) {
      return { error: resolvedLeadTime.error };
    }

    const builtOverrides: TargetOverride[] = [];
    for (let i = 0; i < targetOverrides.length; i += 1) {
      const ov = targetOverrides[i];
      if (!ov.targetName.trim()) {
        return { error: `Target override #${i + 1} requires a target name.` };
      }
      let parsedParams: Record<string, unknown> | undefined;
      if (ov.parametersJson.trim().length > 0) {
        try {
          const parsed: unknown = JSON.parse(ov.parametersJson);
          if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
            return { error: `Target override "${ov.targetName}" parameters must be a JSON object.` };
          }
          parsedParams = parsed as Record<string, unknown>;
        } catch (err) {
          return {
            error: `Target override "${ov.targetName}" has invalid JSON parameters: ${
              err instanceof Error ? err.message : "parse error"
            }`,
          };
        }
      }
      builtOverrides.push({
        targetName: ov.targetName.trim(),
        ...(ov.disabled ? { disabled: true } : {}),
        ...(parsedParams ? { parameters: parsedParams } : {}),
      });
    }

    const spec: ScheduleExceptionSpec = {
      planRef: {
        name: trimmedPlanName,
        ...(trimmedPlanNamespace ? { namespace: trimmedPlanNamespace } : {}),
      },
      type: exceptionType,
      validFrom: rfcFrom,
      validUntil: rfcUntil,
      ...(resolvedLeadTime.value ? { leadTime: resolvedLeadTime.value } : {}),
      windows: windows.map((w) => ({
        start: w.start.trim(),
        end: w.end.trim(),
        daysOfWeek: [...w.daysOfWeek],
      })),
      ...(builtOverrides.length > 0 ? { targetOverrides: builtOverrides } : {}),
    };

    return {
      request: {
        metadata: {
          name: trimmedName,
          namespace: trimmedNamespace,
        },
        spec: withExecutionOverride(spec, executionOverride),
      },
    };
  }

  const previewYaml = useMemo(() => {
    const built = buildPayload();
    if (built.request) {
      return exportScheduleExceptionYaml(built.request);
    }
    return `# Fix validation issue to render full YAML:\n# ${built.error ?? "Incomplete form"}\n`;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    name,
    namespace,
    planName,
    planNamespace,
    exceptionType,
    validFrom,
    validUntil,
    leadTime,
    windows,
    targetOverrides,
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
      if (isEdit && initialException) {
        const { data, error, response } = await client.PUT(
          "/api/v1/exceptions/{namespace}/{name}",
          {
            params: {
              path: {
                namespace: initialException.metadata.namespace,
                name: initialException.metadata.name,
              },
            },
            // Labels and annotations are omitted so the server keeps them as-is;
            // resourceVersion turns a concurrent edit into a 409 instead of a silent overwrite.
            body: {
              metadata: {
                resourceVersion: initialException.metadata.resourceVersion,
              },
              spec: built.request.spec,
            },
          },
        );
        if (error || !data) {
          setApiError(parseApiError(error, response.status));
          return;
        }
        if (onSuccess) {
          onSuccess(data);
        } else if (typeof window !== "undefined") {
          window.location.assign("/exceptions");
        }
      } else {
        const { data, error, response } = await client.POST("/api/v1/exceptions", {
          body: built.request,
        });
        if (error || !data) {
          setApiError(parseApiError(error, response.status));
          return;
        }
        if (onSuccess) {
          onSuccess(data);
        } else if (typeof window !== "undefined") {
          window.location.assign("/exceptions");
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
    if (!isEdit || !initialException || isReadOnly) {
      return;
    }
    setApiError(null);
    setDeleting(true);
    try {
      const client = createBrowserApiClient();
      const { error, response } = await client.DELETE(
        "/api/v1/exceptions/{namespace}/{name}",
        {
          params: {
            path: {
              namespace: initialException.metadata.namespace,
              name: initialException.metadata.name,
            },
          },
        },
      );
      if (error || !response.ok) {
        setApiError(parseApiError(error, response.status));
        return;
      }
      if (onDeleted) {
        onDeleted();
      } else if (typeof window !== "undefined") {
        window.location.assign("/exceptions");
      }
    } catch {
      setApiError({
        status: 500,
        code: "network_error",
        message: "Failed to delete ScheduleException due to a network error.",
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

  return (
    <form className="stack" onSubmit={handleSubmit} noValidate>
      {isEdit && ownership ? (
        <div className="row" style={{ justifyContent: "space-between" }}>
          <OwnershipBadge ownership={ownership} showReference />
          {planName ? (
            <Link
              href={`/plans/${encodeURIComponent(planNamespace || namespace)}/${encodeURIComponent(planName)}`}
              className="btn btn--sm"
            >
              View Target Plan
            </Link>
          ) : null}
        </div>
      ) : null}

      {isReadOnly && ownership ? (
        <div className="banner banner--warning" role="alert" data-gitops-readonly="true">
          <strong>
            Read-only GitOps resource ({formatGitOpsTool(ownership.tool)}
            {ownership.reference ? `: ${ownership.reference}` : ""})
          </strong>
          <div>
            Direct edits and deletion are disabled to prevent GitOps drift.{" "}
            {ownership.reason ? `${ownership.reason} ` : ""}
            Export YAML below to update this ScheduleException via GitOps.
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

      {/* Metadata & Plan Reference */}
      <section className="panel">
        <h2 className="section-title">Exception Identity & Target Plan</h2>
        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          <div className="grid-2">
            <label className="field">
              <span className="field__label">Exception Name</span>
              <input
                type="text"
                className="input"
                value={name}
                onChange={(e) => setName(e.target.value)}
                readOnly={isEdit}
                disabled={isEdit || isReadOnly}
                placeholder="e.g. release-window-suspend"
                required
              />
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

            {availablePlans.length > 0 ? (
              <label className="field">
                <span className="field__label">Select Existing HibernatePlan</span>
                <select
                  className="select"
                  value={
                    availablePlans.some(
                      (p) =>
                        p.metadata.name === planName &&
                        p.metadata.namespace === (planNamespace || namespace),
                    )
                      ? `${planNamespace || namespace}/${planName}`
                      : ""
                  }
                  onChange={(e) => {
                    const selected = availablePlans.find(
                      (p) => `${p.metadata.namespace}/${p.metadata.name}` === e.target.value,
                    );
                    if (selected) {
                      setPlanName(selected.metadata.name);
                      setPlanNamespace(selected.metadata.namespace);
                      if (!isEdit) {
                        setNamespace(selected.metadata.namespace);
                      }
                    }
                  }}
                >
                  <option value="">Choose a plan or enter manually below...</option>
                  {availablePlans.map((p) => (
                    <option
                      key={`${p.metadata.namespace}/${p.metadata.name}`}
                      value={`${p.metadata.namespace}/${p.metadata.name}`}
                    >
                      {p.metadata.namespace}/{p.metadata.name} ({p.spec.schedule.timezone})
                    </option>
                  ))}
                </select>
              </label>
            ) : null}

            <label className="field">
              <span className="field__label">Target Plan Name</span>
              <input
                type="text"
                className="input"
                value={planName}
                onChange={(e) => setPlanName(e.target.value)}
                placeholder="e.g. staging-eu-west"
                required
              />
            </label>

            <label className="field">
              <span className="field__label">Target Plan Namespace</span>
              <input
                type="text"
                className="input"
                value={planNamespace}
                onChange={(e) => setPlanNamespace(e.target.value)}
                placeholder="Defaults to exception namespace"
              />
            </label>
          </div>
        </fieldset>
      </section>

      {/* Exception Type & Validity */}
      <section className="panel">
        <h2 className="section-title">Exception Behavior & Validity Window</h2>
        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          <div className="grid-2">
            <label className="field">
              <span className="field__label">Exception Type</span>
              <select
                className="select"
                value={exceptionType}
                onChange={(e) => setExceptionType(e.target.value as ExceptionType)}
              >
                <option value="suspend">suspend (keep environment active during window)</option>
                <option value="extend">extend (add additional off-hours hibernation)</option>
                <option value="replace">replace (override base schedule completely)</option>
              </select>
              {dropsExecutionOverride ? (
                <span className="field__hint" role="alert" data-execution-override-dropped="true">
                  Suspend exceptions cannot carry an execution override. Saving will remove the
                  existing execution override from this exception.
                </span>
              ) : executionOverride ? (
                <span className="field__hint" data-execution-override-preserved="true">
                  This exception has an execution override. It is kept as-is; edit it in YAML.
                </span>
              ) : null}
            </label>

            <label className="field">
              <span className="field__label">Lead Time (optional, e.g. 30m)</span>
              <input
                type="text"
                className="input"
                value={leadTime}
                onChange={(e) => setLeadTime(e.target.value)}
                placeholder="e.g. 30m or 1h"
                disabled={!leadTimeEnabled}
                data-lead-time-input="true"
              />
              {!leadTimeEnabled ? (
                <span className="field__hint">
                  Lead time applies only to suspend exceptions and is not saved for this type.
                </span>
              ) : null}
            </label>

            <label className="field">
              <span className="field__label">Valid From (UTC)</span>
              <input
                type="datetime-local"
                className="input"
                value={validFrom}
                onChange={(e) => setValidFrom(e.target.value)}
                required
              />
              <span className="field__hint">Serialized as RFC3339 UTC timestamp.</span>
            </label>

            <label className="field">
              <span className="field__label">Valid Until (UTC)</span>
              <input
                type="datetime-local"
                className="input"
                value={validUntil}
                onChange={(e) => setValidUntil(e.target.value)}
                required
              />
            </label>
          </div>
        </fieldset>
      </section>

      {/* Windows */}
      <section className="panel">
        <div className="panel__header">
          <h2 className="section-title" style={{ margin: 0 }}>
            Exception Windows
          </h2>
          <button
            type="button"
            className="btn btn--sm"
            disabled={isReadOnly}
            onClick={() =>
              setWindows((prev) => [
                ...prev,
                { start: "00:00", end: "23:59", daysOfWeek: ["SAT", "SUN"] },
              ])
            }
          >
            Add Window
          </button>
        </div>

        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          <div className="stack">
            {windows.map((win, idx) => (
              <div
                key={idx}
                style={{
                  border: "1px solid var(--border-subtle)",
                  borderRadius: "var(--radius-sm)",
                  padding: "0.75rem",
                }}
              >
                <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.6rem" }}>
                  <strong style={{ fontSize: "0.85rem" }}>Window #{idx + 1}</strong>
                  {windows.length > 1 ? (
                    <button
                      type="button"
                      className="btn btn--sm"
                      onClick={() => setWindows((prev) => prev.filter((_, i) => i !== idx))}
                    >
                      Remove
                    </button>
                  ) : null}
                </div>

                <div className="grid-2" style={{ marginBottom: "0.65rem" }}>
                  <label className="field">
                    <span className="field__label">Start (HH:MM)</span>
                    <input
                      type="text"
                      className="input"
                      value={win.start}
                      onChange={(e) =>
                        setWindows((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, start: e.target.value } : item)),
                        )
                      }
                      placeholder="00:00"
                    />
                  </label>
                  <label className="field">
                    <span className="field__label">End (HH:MM)</span>
                    <input
                      type="text"
                      className="input"
                      value={win.end}
                      onChange={(e) =>
                        setWindows((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, end: e.target.value } : item)),
                        )
                      }
                      placeholder="23:59"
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
                            setWindows((prev) =>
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

      {/* Optional Target Overrides */}
      <section className="panel">
        <div className="panel__header">
          <div>
            <h2 className="section-title" style={{ margin: 0 }}>
              Target Overrides (Optional)
            </h2>
            <p className="field__hint" style={{ margin: "0.2rem 0 0" }}>
              Disable specific targets or override executor parameters while this exception is active.
            </p>
          </div>
          <button
            type="button"
            className="btn btn--sm"
            disabled={isReadOnly}
            onClick={() =>
              setTargetOverrides((prev) => [
                ...prev,
                { targetName: "", disabled: false, parametersJson: "" },
              ])
            }
          >
            Add Override
          </button>
        </div>

        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          {targetOverrides.length === 0 ? (
            <p className="field__hint" style={{ margin: 0 }}>
              No target overrides configured. The exception applies to all targets in the referenced plan.
            </p>
          ) : (
            <div className="stack">
              {targetOverrides.map((ov, idx) => (
                <div
                  key={idx}
                  style={{
                    border: "1px solid var(--border-subtle)",
                    borderRadius: "var(--radius-sm)",
                    padding: "0.75rem",
                  }}
                >
                  <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.5rem" }}>
                    <strong style={{ fontSize: "0.85rem" }}>Override #{idx + 1}</strong>
                    <button
                      type="button"
                      className="btn btn--sm"
                      onClick={() => setTargetOverrides((prev) => prev.filter((_, i) => i !== idx))}
                    >
                      Remove
                    </button>
                  </div>

                  <div className="grid-2">
                    <label className="field">
                      <span className="field__label">Target Name</span>
                      <input
                        type="text"
                        className="input"
                        value={ov.targetName}
                        onChange={(e) =>
                          setTargetOverrides((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, targetName: e.target.value } : item,
                            ),
                          )
                        }
                        placeholder="e.g. primary-db"
                      />
                    </label>
                    <label className="row" style={{ alignSelf: "end", paddingBottom: "0.45rem" }}>
                      <input
                        type="checkbox"
                        checked={ov.disabled}
                        onChange={(e) =>
                          setTargetOverrides((prev) =>
                            prev.map((item, i) =>
                              i === idx ? { ...item, disabled: e.target.checked } : item,
                            ),
                          )
                        }
                      />
                      <span>Disable target during this exception</span>
                    </label>
                  </div>

                  <label className="field" style={{ marginTop: "0.65rem" }}>
                    <span className="field__label">Override Parameters (optional JSON object)</span>
                    <textarea
                      className="textarea mono"
                      value={ov.parametersJson}
                      onChange={(e) =>
                        setTargetOverrides((prev) =>
                          prev.map((item, i) =>
                            i === idx ? { ...item, parametersJson: e.target.value } : item,
                          ),
                        )
                      }
                      placeholder='{"minSize": 2}'
                    />
                  </label>
                </div>
              ))}
            </div>
          )}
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
              Generate a clean Kubernetes ScheduleException manifest from this form.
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
                downloadYamlFile(`${name.trim() || "schedule-exception"}.yaml`, previewYaml)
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
                : "Creating Exception..."
              : isEdit
                ? "Save ScheduleException"
                : "Create ScheduleException"}
          </button>
          <Link href="/exceptions" className="btn">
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
                  {deleting ? "Deleting..." : "Yes, Delete Exception"}
                </button>
                <button
                  type="button"
                  className="btn btn--sm"
                  onClick={() => setConfirmDelete(false)}
                  disabled={deleting}
                >
                  Keep Exception
                </button>
              </>
            ) : (
              <button
                type="button"
                className="btn btn--danger"
                disabled={isReadOnly || deleting}
                onClick={() => setConfirmDelete(true)}
              >
                Delete Exception
              </button>
            )}
          </div>
        ) : null}
      </div>
    </form>
  );
}
