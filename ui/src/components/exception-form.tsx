"use client";

import { ConfirmDeleteDialog } from "@/components/confirm-delete-dialog";
import {
  describeExceptionDeletion,
  shouldSurfaceDeleteErrorOnPage,
} from "@/lib/views/delete-confirmation";
import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { useBasePath } from "@/components/base-path-context";
import { withBasePath } from "@/lib/base-path";
import { AppLink } from "@/components/app-link";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type CreateExceptionRequest,
  type DayOfWeek,
  type ExceptionType,
  type ExecutionOverride,
  type HibernatePlan,
  type ParsedApiError,
  type ScheduleException,
  type ScheduleExceptionSpec,
  type TargetOverride,
} from "@/lib/api/types";
import { isoToDatetimeLocal } from "@/lib/forms/datetime";
import { findExecutor } from "@/lib/executors/catalog";
import { useExecutorCatalog } from "@/lib/executors/use-executor-catalog";
import { findBlockingParamErrors } from "@/lib/executors/validate";
import { parseParams } from "@/lib/params/schema";
import { Combobox } from "./combobox";
import { ParamsEditor } from "./params-editor";
import {
  editWindow,
  loadStoredWindow,
  moveWindowToPlanZone,
  PLAN_ZONE,
  reconcileValidity,
  reconcileWindows,
  resolveEntryZones,
  resolveZone,
  toStoredWindows,
  type ValidityDraft,
  type WindowDraft,
  type ZoneRef,
} from "@/lib/forms/exception-zones";
import { formatOffset, isValidTimezone, offsetMinutes } from "@/lib/forms/timezones";
import { leadTimeApplies, resolveLeadTime, validateScheduleWindow } from "@/lib/forms/validation";
import {
  convertWindow,
  describeWindow,
  findOffsetChange,
  formatDays,
  formatShift,
  zonedWallToInstant,
} from "@/lib/forms/zoned-time";
import { downloadYamlFile, exportScheduleExceptionYaml } from "@/lib/yaml/export";
import { formatGitOpsTool, OwnershipBadge } from "./ownership-badge";
import { useTimezonePreference } from "./timezone-context";
import { formatInTimezone } from "./timezone-timestamp";
import { DEFAULT_NAMESPACE } from "@/lib/forms/defaults";

const ALL_DAYS: DayOfWeek[] = ["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"];

export interface TargetOverrideDraft {
  targetName: string;
  disabled: boolean;
  parametersJson: string;
}

/**
 * Converts target override form drafts into API TargetOverride entries.
 * Disabled targets omit parameters completely because the controller ignores
 * parameters on disabled entries.
 */
export function buildTargetOverrides(
  drafts: TargetOverrideDraft[],
): { overrides: TargetOverride[] } | { error: string } {
  const overrides: TargetOverride[] = [];
  for (let i = 0; i < drafts.length; i += 1) {
    const ov = drafts[i];
    const targetName = ov.targetName.trim();
    if (!targetName) {
      return { error: `Target override #${i + 1} requires a target name.` };
    }
    if (ov.disabled) {
      overrides.push({ targetName, disabled: true });
      continue;
    }
    const parsed = parseParams(ov.parametersJson);
    if (!parsed.ok) {
      return { error: `Target override "${ov.targetName}" has invalid JSON parameters: ${parsed.error}` };
    }
    const parsedParams = Object.keys(parsed.value).length > 0 ? parsed.value : undefined;
    overrides.push({
      targetName,
      ...(parsedParams ? { parameters: parsedParams } : {}),
    });
  }
  return { overrides };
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

function zoneWithOffset(tz: string, atMs: number): string {
  return `${tz} (${formatOffset(offsetMinutes(tz, atMs))})`;
}

function validityError(label: string, draft: ValidityDraft): string | undefined {
  const result = zonedWallToInstant(draft.wall, draft.zone);
  if (result.ok) {
    return undefined;
  }
  if (result.reason === "nonexistent") {
    return `${label} ${draft.wall.replace("T", " ")} does not exist in ${draft.zone}: the clocks jump forward then. Pick a later time.`;
  }
  return `${label} must be a valid date and time.`;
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
 * saving does not erase it. Awake (and deprecated suspend) exceptions drop it
 * because the admission webhook rejects executionOverride on that type.
 */
export function withExecutionOverride(
  spec: ScheduleExceptionSpec,
  executionOverride: ExecutionOverride | undefined,
): ScheduleExceptionSpec {
  if (!executionOverride || spec.type === "awake" || spec.type === "suspend") {
    return spec;
  }
  return { ...spec, executionOverride };
}

export function ExceptionForm({
  mode,
  initialException,
  defaultPlanName = "",
  defaultNamespace = DEFAULT_NAMESPACE,
  onSuccess,
  onDeleted,
}: ExceptionFormProps) {
  const basePath = useBasePath();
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
    initialException?.spec.type ?? "awake",
  );
  // Validity times are typed as wall times in a zone and kept as typed; they become UTC instants
  // on save. They start out in UTC (stored values, or the defaults) and follow the entry zone.
  const [validFrom, setValidFrom] = useState<ValidityDraft>(() => ({
    wall: initialException?.spec.validFrom
      ? isoToDatetimeLocal(initialException.spec.validFrom)
      : defaultStartLocal(),
    zone: "UTC",
  }));
  const [validUntil, setValidUntil] = useState<ValidityDraft>(() => ({
    wall: initialException?.spec.validUntil
      ? isoToDatetimeLocal(initialException.spec.validUntil)
      : defaultEndLocal(),
    zone: "UTC",
  }));
  const [leadTime, setLeadTime] = useState<string>(initialException?.spec.leadTime ?? "");

  // Windows remember the zone they are written in. Stored windows are in the plan's zone.
  const [windows, setWindows] = useState<WindowDraft[]>(
    () =>
      initialException?.spec.windows.map(loadStoredWindow) ?? [
        {
          start: "00:00",
          end: "23:59",
          daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI"],
          zone: PLAN_ZONE,
          pristine: true,
        },
      ],
  );

  const [targetOverrides, setTargetOverrides] = useState<TargetOverrideDraft[]>(() =>
    toTargetOverrideDrafts(initialException?.spec.targetOverrides),
  );

  const executionOverride = initialException?.spec.executionOverride;
  const isAwakeType = exceptionType === "awake" || exceptionType === "suspend";
  const dropsExecutionOverride = Boolean(executionOverride) && isAwakeType;
  const showDeprecatedSuspendOption = initialException?.spec.type === "suspend";
  const leadTimeEnabled = leadTimeApplies(exceptionType);

  const [availablePlans, setAvailablePlans] = useState<HibernatePlan[]>([]);
  const [submitting, setSubmitting] = useState<boolean>(false);
  const [confirmDelete, setConfirmDelete] = useState<boolean>(false);
  const errorBannerRef = useRef<HTMLDivElement>(null);
  const [validationError, setValidationError] = useState<string>("");
  const [apiError, setApiError] = useState<ParsedApiError | null>(null);
  const [showYaml, setShowYaml] = useState<boolean>(false);
  const [copyFeedback, setCopyFeedback] = useState<string>("");

  const { mode: displayMode, viewerTimezone } = useTimezonePreference();
  const executorCatalog = useExecutorCatalog();
  const selectedPlan = availablePlans.find(
    (p) => p.metadata.name === planName.trim() && p.metadata.namespace === (planNamespace.trim() || namespace.trim()),
  );
  const planTimezone =
    selectedPlan && isValidTimezone(selectedPlan.spec.schedule.timezone) ? selectedPlan.spec.schedule.timezone : undefined;
  const entryZones = resolveEntryZones(displayMode, viewerTimezone, planTimezone);

  const fromInstant = zonedWallToInstant(validFrom.wall, validFrom.zone);
  const untilInstant = zonedWallToInstant(validUntil.wall, validUntil.zone);
  const fromMs = fromInstant.ok ? Date.parse(fromInstant.iso) : NaN;
  const untilMs = untilInstant.ok ? Date.parse(untilInstant.iso) : NaN;
  // Windows typed in another zone convert with the offsets in effect when the exception starts.
  const conversionRefMs = Number.isNaN(fromMs) ? Date.now() : fromMs;

  useEffect(() => {
    setValidFrom((draft) => reconcileValidity(draft, entryZones.validity));
    setValidUntil((draft) => reconcileValidity(draft, entryZones.validity));
  }, [entryZones.validity]);

  useEffect(() => {
    setWindows((drafts) => reconcileWindows(drafts, entryZones.windows, planTimezone, conversionRefMs));
  }, [entryZones.windows, planTimezone, conversionRefMs]);

  function zoneLabel(zone: ZoneRef): string {
    if (zone === PLAN_ZONE) {
      return planTimezone ? `${planTimezone}, the plan's timezone` : "the plan's timezone";
    }
    return zone === viewerTimezone ? `${zone}, your timezone` : zone;
  }

  function updateWindow(idx: number, patch: Partial<WindowDraft>) {
    setWindows((prev) => prev.map((item, i) => (i === idx ? editWindow(item, patch) : item)));
  }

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
    if (!validFrom.wall.trim() || !validUntil.wall.trim()) {
      return { error: "Both Valid From and Valid Until are required." };
    }
    const fromError = validityError("Valid From", validFrom);
    if (fromError) {
      return { error: fromError };
    }
    const untilError = validityError("Valid Until", validUntil);
    if (untilError) {
      return { error: untilError };
    }
    if (!fromInstant.ok || !untilInstant.ok) {
      return { error: "Valid From and Valid Until must be valid date-time values." };
    }
    const rfcFrom = fromInstant.iso;
    const rfcUntil = untilInstant.iso;
    if (untilMs <= fromMs) {
      return { error: "Valid Until must be after Valid From." };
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
    const stored = toStoredWindows(windows, planTimezone, conversionRefMs);
    if (!stored.ok) {
      const draft = windows[stored.index];
      const label = `Window #${stored.index + 1}`;
      if (stored.reason === "plan-unknown") {
        return {
          error: `${label} is typed in ${resolveZone(draft.zone, planTimezone) ?? "another zone"}, but the console cannot find the target plan's timezone to convert it. Pick the plan from the list.`,
        };
      }
      if (stored.reason === "inexact" && planTimezone) {
        const converted = convertWindow(draft, resolveZone(draft.zone, planTimezone) ?? planTimezone, planTimezone, conversionRefMs);
        return {
          error: `${label} cannot be stored in ${planTimezone}: there it would hibernate on ${formatDays(
            converted?.startDays ?? [],
          )} but wake on ${formatDays(converted?.endDays ?? [])}. Type it in ${planTimezone} instead.`,
        };
      }
      return { error: `${label} has times the console cannot read.` };
    }

    const resolvedLeadTime = resolveLeadTime(exceptionType, leadTime);
    if (resolvedLeadTime.error) {
      return { error: resolvedLeadTime.error };
    }

    const builtOverridesResult = buildTargetOverrides(targetOverrides);
    if ("error" in builtOverridesResult) {
      return { error: builtOverridesResult.error };
    }
    const builtOverrides = builtOverridesResult.overrides;

    const spec: ScheduleExceptionSpec = {
      planRef: {
        name: trimmedPlanName,
        ...(trimmedPlanNamespace ? { namespace: trimmedPlanNamespace } : {}),
      },
      type: exceptionType,
      validFrom: rfcFrom,
      validUntil: rfcUntil,
      ...(resolvedLeadTime.value ? { leadTime: resolvedLeadTime.value } : {}),
      windows: stored.windows,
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
    planTimezone,
    conversionRefMs,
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
      // The webhook checks override parameters on their own with the executor's validators.
      const paramErrors = await findBlockingParamErrors(
        client,
        (built.request.spec.targetOverrides ?? []).flatMap((ov) => {
          const type = selectedPlan?.spec.targets.find((t) => t.name === ov.targetName)?.type;
          return ov.parameters && type && executorCatalog.source === "server" && findExecutor(executorCatalog.executors, type)
            ? [{ subject: `Target override "${ov.targetName}"`, type, params: ov.parameters as Record<string, unknown> }]
            : [];
        }),
      );
      if (paramErrors) {
        setValidationError(paramErrors);
        return;
      }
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
          window.location.assign(withBasePath("/exceptions", basePath));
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
          window.location.assign(withBasePath("/exceptions", basePath));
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

  async function deleteResource(): Promise<ParsedApiError | null> {
    if (!initialException) {
      return null;
    }
    try {
      const { error, response } = await createBrowserApiClient().DELETE("/api/v1/exceptions/{namespace}/{name}", {
        params: { path: { namespace: initialException.metadata.namespace, name: initialException.metadata.name } },
      });
      return error || !response.ok ? parseApiError(error, response.status) : null;
    } catch {
      return { status: 500, code: "network_error", message: "Couldn't reach the server to delete the exception." };
    }
  }

  function handleDeleteError(error: ParsedApiError): boolean {
    if (shouldSurfaceDeleteErrorOnPage(error)) {
      setConfirmDelete(false);
      setApiError(error);
      return true;
    }
    return false;
  }

  useEffect(() => {
    if (apiError) {
      errorBannerRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  }, [apiError]);

  function afterDelete() {
    if (onDeleted) {
      onDeleted();
    } else if (typeof window !== "undefined") {
      window.location.assign(withBasePath("/exceptions", basePath));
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

  const zoneNote = planTimezone
    ? planTimezone === viewerTimezone
      ? `This plan runs on ${zoneWithOffset(planTimezone, conversionRefMs)}, the same as your browser.`
      : `This plan runs on ${zoneWithOffset(planTimezone, conversionRefMs)}. You're on ${zoneWithOffset(viewerTimezone, conversionRefMs)}.`
    : `No plan picked from the list yet, so the validity period is in your timezone (${zoneWithOffset(viewerTimezone, conversionRefMs)}) and windows are in the plan's own timezone.`;
  const entryNote = planTimezone
    ? `Times below are in ${entryZones.validity}, following the Time selector at the top.`
    : "";

  // A daylight-saving change inside the validity period moves converted windows by the change.
  const convertedFrom = Array.from(
    new Set(
      windows
        .map((w) => resolveZone(w.zone, planTimezone))
        .filter((tz): tz is string => Boolean(tz) && tz !== planTimezone),
    ),
  );
  const offsetWarnings =
    planTimezone && !Number.isNaN(fromMs) && !Number.isNaN(untilMs)
      ? convertedFrom.flatMap((tz) => {
          const change = findOffsetChange(planTimezone, tz, fromMs, untilMs);
          if (!change) {
            return [];
          }
          const direction = change.afterMinutes > change.beforeMinutes ? "later" : "earlier";
          return [
            `Daylight saving changes the gap between ${tz} and ${planTimezone} on ${formatInTimezone(
              new Date(change.atMs).toISOString(),
              entryZones.validity,
            )}. Windows typed in ${tz} are stored with the gap at Valid From, so after that date they run ${formatShift(
              change.afterMinutes - change.beforeMinutes,
            )} ${direction} in ${tz} time. Split the exception at that date, or type the windows in ${planTimezone}.`,
          ];
        })
      : [];

  function validityHint(instant: ReturnType<typeof zonedWallToInstant>, draft: ValidityDraft) {
    if (!instant.ok) {
      return instant.reason === "nonexistent" ? (
        <span className="field__hint field__hint--error" role="alert">
          This time does not exist in {draft.zone}: the clocks jump forward then.
        </span>
      ) : null;
    }
    const showLocal = displayMode === "both" && draft.zone !== viewerTimezone;
    return (
      <span className="field__echo" data-validity-echo="true">
        {showLocal ? `Your time: ${formatInTimezone(instant.iso, viewerTimezone)}. ` : ""}
        Stored as {instant.iso.replace(".000Z", "Z")}.
      </span>
    );
  }

  return (
    <>
    <form className="stack" onSubmit={handleSubmit} noValidate>
      {isEdit && ownership ? (
        <div className="row" style={{ justifyContent: "space-between" }}>
          <OwnershipBadge ownership={ownership} showReference />
          {planName ? (
            <AppLink
              href={`/plans/${encodeURIComponent(planNamespace || namespace)}/${encodeURIComponent(planName)}`}
              className="btn btn--sm"
            >
              View Target Plan
            </AppLink>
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
        <div ref={errorBannerRef} className="banner banner--error" role="alert" data-conflict-error="true">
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
        <div ref={errorBannerRef} className="banner banner--error" role="alert">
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
                placeholder="e.g. release-window-awake"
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
                placeholder={DEFAULT_NAMESPACE}
                required
              />
            </label>

            {availablePlans.length > 0 ? (
              <Combobox
                strict
                label="Select Existing HibernatePlan"
                placeholder="Choose a plan or enter manually below..."
                value={
                  availablePlans.some(
                    (p) =>
                      p.metadata.name === planName &&
                      p.metadata.namespace === (planNamespace || namespace),
                  )
                    ? `${planNamespace || namespace}/${planName}`
                    : ""
                }
                options={availablePlans.map((p) => ({
                  value: `${p.metadata.namespace}/${p.metadata.name}`,
                  meta: p.spec.schedule.timezone,
                }))}
                onChange={(value) => {
                  const selected = availablePlans.find(
                    (p) => `${p.metadata.namespace}/${p.metadata.name}` === value,
                  );
                  if (selected) {
                    setPlanName(selected.metadata.name);
                    setPlanNamespace(selected.metadata.namespace);
                    if (!isEdit) {
                      setNamespace(selected.metadata.namespace);
                    }
                  }
                }}
              />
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
        <p className="zone-note" data-zone-note="true">
          <span>{zoneNote}</span>
          {entryNote ? <span className="zone-note__entry">{entryNote}</span> : null}
        </p>
        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          <div className="grid-2">
            <label className="field">
              <span className="field__label">Exception Type</span>
              <select
                className="select"
                value={exceptionType}
                onChange={(e) => setExceptionType(e.target.value as ExceptionType)}
              >
                <option value="awake">awake (keep environment awake during window)</option>
                <option value="replace">replace (override base schedule completely)</option>
                {showDeprecatedSuspendOption ? (
                  <option value="suspend">suspend (deprecated: migrate to awake)</option>
                ) : null}
              </select>
              {exceptionType === "suspend" ? (
                <div
                  className="banner banner--warning"
                  role="alert"
                  data-deprecated-suspend="true"
                  style={{ marginTop: "0.45rem" }}
                >
                  The <code>suspend</code> exception type is deprecated. Switch to{" "}
                  <code>awake</code> and save to migrate this exception.
                </div>
              ) : null}
              {dropsExecutionOverride ? (
                <span className="field__hint" role="alert" data-execution-override-dropped="true">
                  Awake exceptions cannot carry an execution override. Saving will remove the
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
                  Lead time applies only to awake exceptions and is not saved for this type.
                </span>
              ) : null}
            </label>

            <label className="field">
              <span className="field__label">Valid From ({validFrom.zone})</span>
              <input
                type="datetime-local"
                className="input"
                value={validFrom.wall}
                onChange={(e) => setValidFrom({ wall: e.target.value, zone: validFrom.zone })}
                required
                data-valid-from="true"
              />
              {validityHint(fromInstant, validFrom)}
            </label>

            <label className="field">
              <span className="field__label">Valid Until ({validUntil.zone})</span>
              <input
                type="datetime-local"
                className="input"
                value={validUntil.wall}
                onChange={(e) => setValidUntil({ wall: e.target.value, zone: validUntil.zone })}
                required
                data-valid-until="true"
              />
              {validityHint(untilInstant, validUntil)}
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
                {
                  start: "00:00",
                  end: "23:59",
                  daysOfWeek: ["SAT", "SUN"],
                  zone: entryZones.windows,
                  pristine: true,
                },
              ])
            }
          >
            Add Window
          </button>
        </div>
        <p className="field__hint" style={{ margin: "-0.25rem 0 0.75rem" }}>
          Windows are typed in {zoneLabel(entryZones.windows)}. The controller reads them in the plan&apos;s
          timezone, so the console converts them and shows what it will store.
        </p>
        {offsetWarnings.map((warning) => (
          <div key={warning} className="banner banner--warning" role="alert" style={{ marginBottom: "0.75rem" }}>
            {warning}
          </div>
        ))}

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
                  <strong style={{ fontSize: "0.85rem" }}>
                    Window #{idx + 1}{" "}
                    <span className="muted" style={{ fontWeight: 500 }}>
                      in {zoneLabel(win.zone)}
                    </span>
                  </strong>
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
                      onChange={(e) => updateWindow(idx, { start: e.target.value })}
                      placeholder="00:00"
                    />
                  </label>
                  <label className="field">
                    <span className="field__label">End (HH:MM)</span>
                    <input
                      type="text"
                      className="input"
                      value={win.end}
                      onChange={(e) => updateWindow(idx, { end: e.target.value })}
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
                            updateWindow(idx, {
                              daysOfWeek: active
                                ? win.daysOfWeek.filter((d) => d !== day)
                                : ALL_DAYS.filter((d) => d === day || win.daysOfWeek.includes(d)),
                            })
                          }
                        >
                          {day}
                        </button>
                      );
                    })}
                  </div>
                </div>
                <WindowCaption
                  draft={win}
                  planTimezone={planTimezone}
                  viewerTimezone={viewerTimezone}
                  windowsEntryZone={entryZones.windows}
                  showLocal={displayMode !== "plan"}
                  refMs={conversionRefMs}
                  readOnly={isReadOnly}
                  onTypeInPlanZone={() =>
                    setWindows((prev) =>
                      prev.map((item, i) => (i === idx ? moveWindowToPlanZone(item, planTimezone, conversionRefMs) : item)),
                    )
                  }
                />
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
                    <Combobox
                      label="Target Name"
                      value={ov.targetName}
                      options={(selectedPlan?.spec.targets ?? []).map((t) => ({
                        value: t.name,
                        description: `${t.type} on ${t.connectorRef.kind} ${t.connectorRef.name}`,
                      }))}
                      onChange={(value) =>
                        setTargetOverrides((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, targetName: value } : item)),
                        )
                      }
                      placeholder="e.g. primary-db"
                      hint={selectedPlan ? undefined : "Pick the plan first to choose from its targets."}
                    />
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

                  {ov.disabled ? (
                    <p
                      className="field__hint"
                      data-override-params-disabled="true"
                      style={{ margin: "0.5rem 0 0" }}
                    >
                      Parameters are ignored while this target is disabled.
                    </p>
                  ) : (() => {
                    const type = selectedPlan?.spec.targets.find((t) => t.name === ov.targetName.trim())?.type ?? "";
                    return (
                      <ParamsEditor
                        key={type}
                        label="Override Parameters"
                        executorType={type}
                        executor={type ? findExecutor(executorCatalog.executors, type) : undefined}
                        value={ov.parametersJson}
                        onChange={(value) =>
                          setTargetOverrides((prev) =>
                            prev.map((item, i) => (i === idx ? { ...item, parametersJson: value } : item)),
                          )
                        }
                        placeholder='{"awaitCompletion": {"enabled": true}}'
                        missingTypeHint="Pick one of the plan's targets to get a form for its parameters."
                        allowEmpty
                      />
                    );
                  })()}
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
          <AppLink href="/exceptions" className="btn">
            Cancel
          </AppLink>
        </div>

        {isEdit ? (
          <div className="actions">
            <button
              type="button"
              className="btn btn--danger"
              disabled={isReadOnly}
              onClick={() => setConfirmDelete(true)}
            >
              Delete Exception
            </button>
          </div>
        ) : null}
      </div>
    </form>
    {isEdit && confirmDelete && initialException ? (
      <ConfirmDeleteDialog
        noun="exception"
        namespace={initialException.metadata.namespace}
        name={initialException.metadata.name}
        consequences={describeExceptionDeletion(initialException)}
        onConfirm={deleteResource}
        onError={handleDeleteError}
        onCancel={() => setConfirmDelete(false)}
        onDeleted={afterDelete}
      />
    ) : null}
    </>
  );
}

interface WindowCaptionProps {
  draft: WindowDraft;
  planTimezone: string | undefined;
  viewerTimezone: string;
  windowsEntryZone: ZoneRef;
  /** Echo the operator's own time under plan-zone windows (Both, and windows kept in plan time). */
  showLocal: boolean;
  refMs: number;
  readOnly: boolean;
  onTypeInPlanZone: () => void;
}

// What the console will store for a window, or why it cannot, under the window's fields.
function WindowCaption({
  draft,
  planTimezone,
  viewerTimezone,
  windowsEntryZone,
  showLocal,
  refMs,
  readOnly,
  onTypeInPlanZone,
}: WindowCaptionProps) {
  if (!planTimezone) {
    return null;
  }
  const from = resolveZone(draft.zone, planTimezone) ?? planTimezone;

  if (from !== planTimezone) {
    const stored = convertWindow(draft, from, planTimezone, refMs);
    if (!stored) {
      return null;
    }
    if (stored.exact) {
      return (
        <p className="field__echo" style={{ margin: "0.6rem 0 0" }} data-window-stored="true">
          Stored in {planTimezone} as {describeWindow(stored)}.
        </p>
      );
    }
    return (
      <div className="banner banner--warning" role="alert" style={{ marginTop: "0.6rem" }} data-window-inexact="true">
        <p style={{ margin: 0 }}>
          This window cannot be stored exactly in {planTimezone}: there it would hibernate on{" "}
          {formatDays(stored.startDays)} but wake on {formatDays(stored.endDays)}, and a window has one set of
          days for both.
        </p>
        <button
          type="button"
          className="btn btn--sm"
          style={{ marginTop: "0.5rem" }}
          disabled={readOnly}
          onClick={onTypeInPlanZone}
        >
          Type this window in {planTimezone}
        </button>
      </div>
    );
  }

  // Written in the plan's zone: show the operator's own time beside it.
  if (viewerTimezone === planTimezone) {
    return null;
  }
  const local = convertWindow(draft, planTimezone, viewerTimezone, refMs);
  if (!local) {
    return null;
  }
  const keptInPlanZone = windowsEntryZone !== PLAN_ZONE && !draft.pristine;
  if (!showLocal && !keptInPlanZone) {
    return null;
  }
  return (
    <p className="field__echo" style={{ margin: "0.6rem 0 0" }} data-window-local="true">
      {keptInPlanZone && !local.exact
        ? `Shown in ${planTimezone}: in your timezone this window's start and end fall on different days, so it can only be typed in the plan's time. `
        : ""}
      Your time ({viewerTimezone}): {describeWindow(local)}.
    </p>
  );
}
