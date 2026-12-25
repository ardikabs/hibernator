"use client";

import { ConfirmDeleteDialog } from "@/components/confirm-delete-dialog";
import {
  ConfirmWriteDialog,
  shouldSurfaceWriteErrorOnPage,
  type ConfirmWriteItem,
} from "@/components/confirm-write-dialog";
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
import {
  buildExceptionAnnotations,
  EXCEPTION_REASON_ANNOTATION,
  EXCEPTION_REFERENCE_ANNOTATION,
  generateExceptionName,
  generateUniqueExceptionNames,
} from "@/lib/forms/exception-name";
import { parseParams } from "@/lib/params/schema";
import { Combobox } from "./combobox";
import { ParamsEditor } from "./params-editor";
import {
  dropPlanTimezoneWindows,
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
import {
  downloadYamlFile,
  exportScheduleExceptionsYaml,
  exportScheduleExceptionYaml,
} from "@/lib/yaml/export";
import { formatGitOpsTool, OwnershipBadge } from "./ownership-badge";
import { useTimezonePreference } from "./timezone-context";
import { formatInTimezone } from "./timezone-timestamp";
import { DEFAULT_NAMESPACE } from "@/lib/forms/defaults";

const ALL_DAYS: DayOfWeek[] = ["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"];
const MAX_COLLISION_RETRIES = 3;
const DNS_SUBDOMAIN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/;

/**
 * Validates a literal Kubernetes ScheduleException name (DNS-1123 subdomain).
 */
export function validateExceptionName(raw: string): string | undefined {
  const trimmed = raw.trim();
  if (!trimmed) {
    return "Exception name is required.";
  }
  if (trimmed.length > 253 || !DNS_SUBDOMAIN.test(trimmed)) {
    return "Exception name must be a valid DNS-1123 name (lowercase letters, digits, '-' and '.', starting and ending with a letter or digit).";
  }
  return undefined;
}

export interface TargetOverrideDraft {
  targetName: string;
  disabled: boolean;
  parametersJson: string;
}

export interface BulkCreateItemResult {
  planKey: string;
  planName: string;
  planNamespace: string;
  request: CreateExceptionRequest;
  status: "succeeded" | "failed";
  created?: ScheduleException;
  error?: ParsedApiError;
}

/**
 * Filters candidate plans in bulk create mode by namespace and a free-text query
 * that matches plan name, namespace, `namespace/name`, or `key=value` labels.
 */
export function matchesPlanFilter(
  plan: Pick<HibernatePlan, "metadata">,
  namespaceFilter: string,
  query: string,
): boolean {
  if (namespaceFilter && plan.metadata.namespace !== namespaceFilter) {
    return false;
  }
  const tokens = query
    .trim()
    .toLowerCase()
    .split(/[\s,]+/)
    .filter(Boolean);
  if (tokens.length === 0) {
    return true;
  }

  const name = plan.metadata.name.toLowerCase();
  const ns = plan.metadata.namespace.toLowerCase();
  const qualified = `${ns}/${name}`;
  const labelPairs = Object.entries(plan.metadata.labels ?? {}).map(
    ([k, v]) => [k.toLowerCase(), v.toLowerCase()] as const,
  );

  return tokens.every((token) => {
    const eqIdx = token.indexOf("=");
    if (eqIdx !== -1) {
      const key = token.slice(0, eqIdx);
      const val = token.slice(eqIdx + 1);
      if (!key) {
        return true;
      }
      return labelPairs.some(
        ([labelKey, labelVal]) => labelKey === key && (val === "" || labelVal === val),
      );
    }
    return (
      name.includes(token) ||
      ns.includes(token) ||
      qualified.includes(token) ||
      labelPairs.some(([labelKey, labelVal]) => labelKey.includes(token) || labelVal.includes(token))
    );
  });
}

/**
 * Determines timezone behavior across one or more selected plans.
 * When all selected plans share a single valid timezone, full timezone-aware
 * conversion is enabled; when multiple distinct timezones are selected or any
 * selected plan lacks a valid timezone, windows lock to each plan's own
 * timezone (`@plan`).
 */
export function resolveBulkPlanTimezones(plans: ReadonlyArray<Pick<HibernatePlan, "spec">>): {
  sharedTimezone: string | undefined;
  distinctTimezones: string[];
  isMultiTimezone: boolean;
} {
  const seen = new Set<string>();
  let hasInvalid = false;
  for (const plan of plans) {
    const tz = plan.spec.schedule.timezone;
    if (isValidTimezone(tz)) {
      seen.add(tz);
    } else {
      hasInvalid = true;
    }
  }
  const distinctTimezones = Array.from(seen).sort();
  if (distinctTimezones.length === 1 && !hasInvalid) {
    return { sharedTimezone: distinctTimezones[0], distinctTimezones, isMultiTimezone: false };
  }
  return {
    sharedTimezone: undefined,
    distinctTimezones,
    isMultiTimezone: distinctTimezones.length > 1,
  };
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

function makePlanKey(ns: string, name: string): string {
  return `${ns}/${name}`;
}

function parsePlanKey(key: string): { namespace: string; name: string } {
  const idx = key.indexOf("/");
  if (idx === -1) {
    return { namespace: DEFAULT_NAMESPACE, name: key };
  }
  return { namespace: key.slice(0, idx), name: key.slice(idx + 1) };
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

interface CreateTarget {
  key: string;
  namespace: string;
  name: string;
  plan?: HibernatePlan;
}

interface PendingSubmission {
  mode: "edit" | "create-single" | "create-bulk";
  requests: CreateExceptionRequest[];
  annotations?: Record<string, string>;
  reason: string;
  reference: string;
  isMultiTimezone: boolean;
  distinctTimezones: string[];
  planTimezone: string | undefined;
  dropsExecutionOverride: boolean;
  exceptionType: ExceptionType;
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

  // Edit mode identity & single-plan literal name (preserved when toggling between single and bulk create).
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

  // Create mode multi-plan targeting + auto-generated names (`exception-YYYYMMDD-xxxx`) for bulk mode.
  const [selectedPlanKeys, setSelectedPlanKeys] = useState<string[]>(() => {
    if (isEdit) {
      return [];
    }
    const trimmedPlan = defaultPlanName.trim();
    if (!trimmedPlan) {
      return [];
    }
    const trimmedNs = defaultNamespace.trim() || DEFAULT_NAMESPACE;
    return [makePlanKey(trimmedNs, trimmedPlan)];
  });
  const [planNamespaceFilter, setPlanNamespaceFilter] = useState<string>("");
  const [planSearchQuery, setPlanSearchQuery] = useState<string>("");
  const [generatedNames, setGeneratedNames] = useState<Record<string, string>>({});

  // Reason (`hibernator.ardikabs.com/purpose`) & Source/Reference (`hibernator.ardikabs.com/reference`).
  const [reason, setReason] = useState<string>(
    initialException?.metadata.annotations?.[EXCEPTION_REASON_ANNOTATION] ?? "",
  );
  const [reference, setReference] = useState<string>(
    initialException?.metadata.annotations?.[EXCEPTION_REFERENCE_ANNOTATION] ?? "",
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
  const [plansLoaded, setPlansLoaded] = useState<boolean>(false);
  const [plansRestricted, setPlansRestricted] = useState<boolean>(false);
  const [validating, setValidating] = useState<boolean>(false);
  const [submitting, setSubmitting] = useState<boolean>(false);
  const [retryingFailed, setRetryingFailed] = useState<boolean>(false);
  const [pendingSubmission, setPendingSubmission] = useState<PendingSubmission | null>(null);
  const [dialogError, setDialogError] = useState<string>("");
  const [bulkResults, setBulkResults] = useState<BulkCreateItemResult[] | null>(null);
  const bulkResultsRef = useRef<HTMLElement>(null);
  const [confirmDelete, setConfirmDelete] = useState<boolean>(false);
  const errorBannerRef = useRef<HTMLDivElement>(null);
  const [validationError, setValidationError] = useState<string>("");
  const [apiError, setApiError] = useState<ParsedApiError | null>(null);
  const [showYaml, setShowYaml] = useState<boolean>(false);
  const [copyFeedback, setCopyFeedback] = useState<string>("");

  const { mode: displayMode, viewerTimezone } = useTimezonePreference();
  const executorCatalog = useExecutorCatalog();

  // Plans available to pick in create mode.
  const planByKey = useMemo(() => {
    const map = new Map<string, HibernatePlan>();
    for (const p of availablePlans) {
      map.set(makePlanKey(p.metadata.namespace, p.metadata.name), p);
    }
    return map;
  }, [availablePlans]);

  const planNamespaces = useMemo(() => {
    return Array.from(new Set(availablePlans.map((p) => p.metadata.namespace))).sort();
  }, [availablePlans]);

  const filteredPlans = useMemo(() => {
    return availablePlans.filter((p) => matchesPlanFilter(p, planNamespaceFilter, planSearchQuery));
  }, [availablePlans, planNamespaceFilter, planSearchQuery]);

  // Manual single-plan fallback activates in create mode when plan list cannot be loaded or is empty.
  const useManualPlanFallback = !isEdit && (plansRestricted || (plansLoaded && availablePlans.length === 0));

  // Effective target list in create mode (either selected plans or manual fallback).
  const createTargets = useMemo((): CreateTarget[] => {
    if (isEdit) {
      return [];
    }
    if (useManualPlanFallback) {
      const trimmedPlan = planName.trim();
      const trimmedNs = planNamespace.trim() || namespace.trim() || DEFAULT_NAMESPACE;
      if (!trimmedPlan) {
        return [];
      }
      return [{ key: makePlanKey(trimmedNs, trimmedPlan), namespace: trimmedNs, name: trimmedPlan }];
    }
    return selectedPlanKeys.map((key) => {
      const parsed = parsePlanKey(key);
      const plan = planByKey.get(key);
      return {
        key,
        namespace: plan?.metadata.namespace ?? parsed.namespace,
        name: plan?.metadata.name ?? parsed.name,
        plan,
      };
    });
  }, [isEdit, useManualPlanFallback, planName, planNamespace, namespace, selectedPlanKeys, planByKey]);

  const isBulkCreate = !isEdit && createTargets.length > 1;

  // Assign auto-generated `exception-YYYYMMDD-xxxx` names on the client for bulk mode (avoids SSR hydration mismatch).
  useEffect(() => {
    if (isEdit || selectedPlanKeys.length === 0) {
      return;
    }
    setGeneratedNames((prev) => {
      const missing = selectedPlanKeys.filter((k) => !prev[k]);
      if (missing.length === 0) {
        return prev;
      }
      const existingValues = Object.values(prev);
      const fresh = generateUniqueExceptionNames(missing.length, new Date(), existingValues);
      const next = { ...prev };
      missing.forEach((key, idx) => {
        next[key] = fresh[idx];
      });
      return next;
    });
  }, [isEdit, selectedPlanKeys]);

  function regenerateNames(keys: string[] = selectedPlanKeys, exclude?: Iterable<string>) {
    if (keys.length === 0) {
      setGeneratedNames({});
      return;
    }
    const fresh = generateUniqueExceptionNames(keys.length, new Date(), exclude);
    const next: Record<string, string> = {};
    keys.forEach((key, idx) => {
      next[key] = fresh[idx];
    });
    setGeneratedNames(next);
  }

  function togglePlanSelection(planKey: string) {
    setSelectedPlanKeys((prev) =>
      prev.includes(planKey) ? prev.filter((k) => k !== planKey) : [...prev, planKey],
    );
  }

  function selectAllMatchingPlans() {
    const matchingKeys = filteredPlans.map((p) => makePlanKey(p.metadata.namespace, p.metadata.name));
    setSelectedPlanKeys((prev) => Array.from(new Set([...prev, ...matchingKeys])));
  }

  function clearSelectedPlans() {
    setSelectedPlanKeys([]);
  }

  // Selected single plan (for edit mode or single-plan create mode target autocomplete & timezone).
  const selectedPlan = useMemo(() => {
    if (isEdit) {
      return availablePlans.find(
        (p) =>
          p.metadata.name === planName.trim() &&
          p.metadata.namespace === (planNamespace.trim() || namespace.trim()),
      );
    }
    if (createTargets.length === 1) {
      return createTargets[0].plan;
    }
    return undefined;
  }, [isEdit, availablePlans, planName, planNamespace, namespace, createTargets]);

  const selectedPlanObjects = useMemo(() => {
    if (isEdit) {
      return selectedPlan ? [selectedPlan] : [];
    }
    return createTargets
      .map((t) => t.plan)
      .filter((p): p is HibernatePlan => Boolean(p));
  }, [isEdit, selectedPlan, createTargets]);

  const bulkTz = useMemo(() => resolveBulkPlanTimezones(selectedPlanObjects), [selectedPlanObjects]);
  const isMultiTimezone = !isEdit && bulkTz.isMultiTimezone;
  // When all selected plans resolve to the same valid timezone, use it; otherwise lock windows to @plan.
  const allTargetsResolved = isEdit || createTargets.length === selectedPlanObjects.length;
  const planTimezone = !isMultiTimezone && allTargetsResolved ? bulkTz.sharedTimezone : undefined;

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

  // Track the previous single planTimezone so dropping to undefined (multi-TZ, clearing all plans,
  // or unresolved plan) converts viewer-TZ windows cleanly via prevPlanTz and never leaves a window
  // stranded in a viewer timezone or double-shifted on round-trip.
  const prevPlanTzRef = useRef<string | undefined>(planTimezone);
  useEffect(() => {
    const prevPlanTz = prevPlanTzRef.current;
    prevPlanTzRef.current = planTimezone;
    setWindows((drafts) => {
      if (!planTimezone) {
        return dropPlanTimezoneWindows(drafts, prevPlanTz, conversionRefMs);
      }
      return reconcileWindows(drafts, entryZones.windows, planTimezone, conversionRefMs);
    });
  }, [entryZones.windows, planTimezone, conversionRefMs]);

  function zoneLabel(zone: ZoneRef): string {
    if (zone === PLAN_ZONE) {
      if (isMultiTimezone) {
        return "each plan's own timezone";
      }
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
      .then(({ data, error, response }) => {
        if (!active) {
          return;
        }
        setPlansLoaded(true);
        if (error || !data) {
          if (response.status === 403) {
            setPlansRestricted(true);
          }
          return;
        }
        setAvailablePlans(data.items ?? []);
      })
      .catch(() => {
        if (!active) {
          return;
        }
        setPlansLoaded(true);
        setPlansRestricted(true);
      });
    return () => {
      active = false;
    };
  }, []);

  function resolvedNameForTarget(targetKey: string): string {
    return generatedNames[targetKey] || "exception-pending";
  }

  function ensureUniqueBulkNameMap(
    targets: ReadonlyArray<CreateTarget>,
    exclude?: Iterable<string>,
  ): Record<string, string> {
    const used = new Set<string>(exclude);
    const next: Record<string, string> = {};
    let changed = false;

    for (const target of targets) {
      let excName = generatedNames[target.key];
      if (!excName || used.has(excName)) {
        excName = generateUniqueExceptionNames(1, new Date(), used)[0];
        changed = true;
      }
      used.add(excName);
      next[target.key] = excName;
    }

    if (changed) {
      setGeneratedNames((prev) => ({ ...prev, ...next }));
    }
    return next;
  }

  function buildPayloads(options?: {
    targets?: ReadonlyArray<CreateTarget>;
    nameMap?: Record<string, string>;
    preview?: boolean;
    forceBulk?: boolean;
  }): {
    requests?: CreateExceptionRequest[];
    editAnnotations?: Record<string, string>;
    error?: string;
  } {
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
        const converted = convertWindow(
          draft,
          resolveZone(draft.zone, planTimezone) ?? planTimezone,
          planTimezone,
          conversionRefMs,
        );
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

    const targets = options?.targets ?? createTargets;
    const treatAsBulk = !isEdit && (Boolean(options?.forceBulk) || targets.length > 1);

    // Target overrides apply only to edit mode or single-plan create mode.
    const includeOverrides = isEdit || !treatAsBulk;
    let builtOverrides: TargetOverride[] = [];
    if (includeOverrides) {
      const builtOverridesResult = buildTargetOverrides(targetOverrides);
      if ("error" in builtOverridesResult) {
        return { error: builtOverridesResult.error };
      }
      builtOverrides = builtOverridesResult.overrides;
    }

    if (isEdit) {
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

      const editAnnotations = buildExceptionAnnotations(
        initialException?.metadata.annotations,
        reason,
        reference,
      );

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
        editAnnotations,
        requests: [
          {
            metadata: {
              name: trimmedName,
              namespace: trimmedNamespace,
              ...(Object.keys(editAnnotations).length > 0 ? { annotations: editAnnotations } : {}),
            },
            spec: withExecutionOverride(spec, executionOverride),
          },
        ],
      };
    }

    // Create mode (single or bulk).
    if (targets.length === 0) {
      return {
        error: useManualPlanFallback
          ? "Target HibernatePlan name is required."
          : "Select at least one target HibernatePlan.",
      };
    }

    const createAnnotations = buildExceptionAnnotations(undefined, reason, reference);
    const hasCreateAnnotations = Object.keys(createAnnotations).length > 0;

    if (!treatAsBulk) {
      const nameError = validateExceptionName(name);
      if (nameError) {
        return { error: nameError };
      }
      const target = targets[0];
      const spec: ScheduleExceptionSpec = {
        planRef: {
          name: target.name,
          namespace: target.namespace,
        },
        type: exceptionType,
        validFrom: rfcFrom,
        validUntil: rfcUntil,
        ...(resolvedLeadTime.value ? { leadTime: resolvedLeadTime.value } : {}),
        windows: stored.windows,
        ...(builtOverrides.length > 0 ? { targetOverrides: builtOverrides } : {}),
      };

      return {
        requests: [
          {
            metadata: {
              name: name.trim(),
              namespace: target.namespace,
              ...(hasCreateAnnotations ? { annotations: { ...createAnnotations } } : {}),
            },
            spec,
          },
        ],
      };
    }

    // Bulk create mode: pure lookup from pre-generated names (no random generation during render).
    const names = options?.nameMap ?? generatedNames;
    const requests: CreateExceptionRequest[] = [];
    for (let idx = 0; idx < targets.length; idx += 1) {
      const target = targets[idx];
      const excName = names[target.key];
      if (!excName && !options?.preview) {
        return { error: "Generated exception names are still initializing. Please try again." };
      }

      const spec: ScheduleExceptionSpec = {
        planRef: {
          name: target.name,
          namespace: target.namespace,
        },
        type: exceptionType,
        validFrom: rfcFrom,
        validUntil: rfcUntil,
        ...(resolvedLeadTime.value ? { leadTime: resolvedLeadTime.value } : {}),
        windows: stored.windows,
      };

      requests.push({
        metadata: {
          name: excName || "exception-pending",
          namespace: target.namespace,
          ...(hasCreateAnnotations ? { annotations: { ...createAnnotations } } : {}),
        },
        spec,
      });
    }

    return { requests };
  }

  const previewYaml = useMemo(() => {
    const built = buildPayloads({ preview: true });
    if (built.requests && built.requests.length > 0) {
      return built.requests.length === 1
        ? exportScheduleExceptionYaml(built.requests[0])
        : exportScheduleExceptionsYaml(built.requests);
    }
    return `# Fix validation issue to render full YAML:\n# ${built.error ?? "Incomplete form"}\n`;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    name,
    namespace,
    planName,
    planNamespace,
    createTargets,
    generatedNames,
    reason,
    reference,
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
    if (isReadOnly || validating || submitting) {
      return;
    }

    setValidationError("");
    setApiError(null);
    setDialogError("");

    const bulkNameMap = isBulkCreate ? ensureUniqueBulkNameMap(createTargets) : undefined;
    const built = buildPayloads({ nameMap: bulkNameMap });
    if (!built.requests || built.requests.length === 0) {
      setValidationError(built.error ?? "Please correct the highlighted fields.");
      return;
    }

    setValidating(true);
    try {
      const client = createBrowserApiClient();
      // The webhook checks override parameters on their own with the executor's validators.
      const overridesToCheck = built.requests.length === 1 ? built.requests[0].spec.targetOverrides ?? [] : [];
      const paramErrors = await findBlockingParamErrors(
        client,
        overridesToCheck.flatMap((ov) => {
          const type = selectedPlan?.spec.targets.find((t) => t.name === ov.targetName)?.type;
          return ov.parameters &&
            type &&
            executorCatalog.source === "server" &&
            findExecutor(executorCatalog.executors, type)
            ? [{ subject: `Target override "${ov.targetName}"`, type, params: ov.parameters as Record<string, unknown> }]
            : [];
        }),
      );
      if (paramErrors) {
        setValidationError(paramErrors);
        return;
      }

      setPendingSubmission({
        mode: isEdit ? "edit" : built.requests.length > 1 ? "create-bulk" : "create-single",
        requests: built.requests,
        annotations: built.editAnnotations,
        reason,
        reference,
        isMultiTimezone,
        distinctTimezones: bulkTz.distinctTimezones,
        planTimezone,
        dropsExecutionOverride,
        exceptionType,
      });
    } catch {
      setApiError({
        status: 500,
        code: "network_error",
        message: "Failed to reach the API server. Please try again.",
      });
    } finally {
      setValidating(false);
    }
  }

  async function createOneWithCollisionRetry(
    client: ReturnType<typeof createBrowserApiClient>,
    req: CreateExceptionRequest,
    usedNames: Set<string>,
  ): Promise<
    | { ok: true; exception: ScheduleException; request: CreateExceptionRequest }
    | { ok: false; error: ParsedApiError; request: CreateExceptionRequest }
  > {
    let currentReq: CreateExceptionRequest = {
      ...req,
      metadata: { ...req.metadata },
    };

    for (let attempt = 1; attempt <= MAX_COLLISION_RETRIES; attempt += 1) {
      try {
        const { data, error, response } = await client.POST("/api/v1/exceptions", {
          body: currentReq,
        });
        if (!error && data) {
          return { ok: true, exception: data, request: currentReq };
        }
        const parsed = parseApiError(error, response.status);
        if (
          parsed.status === 409 &&
          parsed.code === "already_exists" &&
          attempt < MAX_COLLISION_RETRIES
        ) {
          const freshName = generateUniqueExceptionNames(1, new Date(), usedNames)[0];
          usedNames.add(freshName);
          currentReq = {
            ...currentReq,
            metadata: { ...currentReq.metadata, name: freshName },
          };
          continue;
        }
        return { ok: false, error: parsed, request: currentReq };
      } catch {
        return {
          ok: false,
          error: {
            status: 500,
            code: "network_error",
            message: "Failed to reach the API server. Please try again.",
          },
          request: currentReq,
        };
      }
    }

    return {
      ok: false,
      error: {
        status: 409,
        code: "already_exists",
        message: "Generated exception name collided after multiple attempts. Please retry.",
      },
      request: currentReq,
    };
  }

  async function confirmWrite() {
    if (!pendingSubmission || submitting) {
      return;
    }

    setSubmitting(true);
    setDialogError("");
    setApiError(null);

    try {
      const client = createBrowserApiClient();

      if (pendingSubmission.mode === "edit" && initialException) {
        const req = pendingSubmission.requests[0];
        const { data, error, response } = await client.PUT(
          "/api/v1/exceptions/{namespace}/{name}",
          {
            params: {
              path: {
                namespace: initialException.metadata.namespace,
                name: initialException.metadata.name,
              },
            },
            body: {
              metadata: {
                annotations: pendingSubmission.annotations ?? {},
                resourceVersion: initialException.metadata.resourceVersion,
              },
              spec: req.spec,
            },
          },
        );
        if (error || !data) {
          const parsed = parseApiError(error, response.status);
          if (shouldSurfaceWriteErrorOnPage(parsed)) {
            setPendingSubmission(null);
            setApiError(parsed);
          } else {
            setDialogError(parsed.message);
          }
          return;
        }
        setPendingSubmission(null);
        if (onSuccess) {
          onSuccess(data);
        } else if (typeof window !== "undefined") {
          window.location.assign(withBasePath("/exceptions", basePath));
        }
        return;
      }

      if (pendingSubmission.mode === "create-single") {
        // Single-plan creation submits the exact literal name entered by the user;
        // never silently mutate/regenerate on 409 already_exists.
        const req = pendingSubmission.requests[0];
        const { data, error, response } = await client.POST("/api/v1/exceptions", {
          body: req,
        });
        if (error || !data) {
          const parsed = parseApiError(error, response.status);
          if (shouldSurfaceWriteErrorOnPage(parsed)) {
            setPendingSubmission(null);
            setApiError(parsed);
          } else {
            setDialogError(parsed.message);
          }
          return;
        }
        setPendingSubmission(null);
        if (onSuccess) {
          onSuccess(data);
        } else if (typeof window !== "undefined") {
          window.location.assign(
            withBasePath(
              `/exceptions/${encodeURIComponent(data.metadata.namespace)}/${encodeURIComponent(data.metadata.name)}/edit`,
              basePath,
            ),
          );
        }
        return;
      }

      // Bulk create mode: submit each plan sequentially with collision retry and collect per-plan results.
      const usedNames = new Set<string>(pendingSubmission.requests.map((r) => r.metadata.name));
      const outcomes: BulkCreateItemResult[] = [];
      for (const req of pendingSubmission.requests) {
        const targetNs = req.spec.planRef.namespace || req.metadata.namespace;
        const targetName = req.spec.planRef.name;
        const planKey = makePlanKey(targetNs, targetName);
        const result = await createOneWithCollisionRetry(client, req, usedNames);
        if (result.ok) {
          outcomes.push({
            planKey,
            planName: targetName,
            planNamespace: targetNs,
            request: result.request,
            status: "succeeded",
            created: result.exception,
          });
        } else {
          outcomes.push({
            planKey,
            planName: targetName,
            planNamespace: targetNs,
            request: result.request,
            status: "failed",
            error: result.error,
          });
        }
      }
      setPendingSubmission(null);
      setBulkResults(outcomes);
      // Remove all succeeded plans from the active selection so they can never be
      // accidentally re-created as duplicates, and roll fresh names for failed targets.
      const failedKeys = outcomes.filter((o) => o.status === "failed").map((o) => o.planKey);
      setSelectedPlanKeys(failedKeys);
      regenerateNames(failedKeys, usedNames);
    } catch {
      setDialogError("Failed to reach the API server. Please try again.");
    } finally {
      setSubmitting(false);
    }
  }

  async function retryFailedBulkItems() {
    if (!bulkResults || retryingFailed) {
      return;
    }
    const failed = bulkResults.filter((item) => item.status === "failed");
    if (failed.length === 0) {
      return;
    }

    setValidationError("");
    setApiError(null);

    const failedTargets: CreateTarget[] = failed.map((item) => ({
      key: item.planKey,
      namespace: item.planNamespace,
      name: item.planName,
      plan: planByKey.get(item.planKey),
    }));
    const usedNames = new Set<string>(
      bulkResults.map((item) => item.created?.metadata.name ?? item.request.metadata.name),
    );
    const freshBatch = generateUniqueExceptionNames(failedTargets.length, new Date(), usedNames);
    const retryNameMap: Record<string, string> = {};
    failedTargets.forEach((target, idx) => {
      retryNameMap[target.key] = freshBatch[idx];
      usedNames.add(freshBatch[idx]);
    });

    // Rebuild fresh payloads from current form state with validation so any edits
    // made to resolve 422/400 rejections take effect immediately.
    const built = buildPayloads({
      targets: failedTargets,
      nameMap: retryNameMap,
      forceBulk: true,
    });
    if (!built.requests || built.requests.length === 0) {
      setValidationError(built.error ?? "Please correct the highlighted fields before retrying.");
      return;
    }

    setRetryingFailed(true);
    try {
      const client = createBrowserApiClient();
      const updatedByPlanKey = new Map<string, BulkCreateItemResult>();

      for (let i = 0; i < failed.length; i += 1) {
        const item = failed[i];
        const reqToRetry = built.requests[i];
        const result = await createOneWithCollisionRetry(client, reqToRetry, usedNames);
        if (result.ok) {
          updatedByPlanKey.set(item.planKey, {
            ...item,
            request: result.request,
            status: "succeeded",
            created: result.exception,
            error: undefined,
          });
        } else {
          updatedByPlanKey.set(item.planKey, {
            ...item,
            request: result.request,
            status: "failed",
            error: result.error,
          });
        }
      }

      const merged = bulkResults.map((entry) => updatedByPlanKey.get(entry.planKey) ?? entry);
      setBulkResults(merged);
      const stillFailedKeys = merged.filter((o) => o.status === "failed").map((o) => o.planKey);
      setSelectedPlanKeys(stillFailedKeys);
      regenerateNames(stillFailedKeys, usedNames);
    } finally {
      setRetryingFailed(false);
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

  useEffect(() => {
    if (bulkResults) {
      bulkResultsRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  }, [bulkResults]);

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

  const zoneNote = isMultiTimezone
    ? `Selected plans use different timezones (${bulkTz.distinctTimezones.join(", ")}). Windows below are entered in each target plan's own timezone.`
    : planTimezone
      ? planTimezone === viewerTimezone
        ? `This plan runs on ${zoneWithOffset(planTimezone, conversionRefMs)}, the same as your browser.`
        : `This plan runs on ${zoneWithOffset(planTimezone, conversionRefMs)}. You're on ${zoneWithOffset(viewerTimezone, conversionRefMs)}.`
      : `No plan picked from the list yet, so the validity period is in your timezone (${zoneWithOffset(viewerTimezone, conversionRefMs)}) and windows are in the plan's own timezone.`;
  const entryNote =
    planTimezone && !isMultiTimezone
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

  const bulkSucceeded = bulkResults?.filter((r) => r.status === "succeeded") ?? [];
  const bulkFailed = bulkResults?.filter((r) => r.status === "failed") ?? [];

  const yamlDownloadName =
    isEdit || !isBulkCreate
      ? `${name.trim() || "schedule-exception"}.yaml`
      : "schedule-exceptions.yaml";

  return (
    <>
    {bulkResults ? (
      <section
        ref={bulkResultsRef}
        className="panel bulk-results-panel"
        aria-label="Bulk ScheduleException creation results"
        data-bulk-results="true"
      >
        <div className="panel__header">
          <div>
            <h2 className="section-title" style={{ margin: 0 }}>
              {bulkFailed.length === 0
                ? `Created ${bulkSucceeded.length} ScheduleExceptions`
                : `Bulk creation completed with ${bulkFailed.length} failure${bulkFailed.length === 1 ? "" : "s"}`}
            </h2>
            <p className="field__hint" style={{ margin: "0.2rem 0 0" }}>
              {bulkSucceeded.length} succeeded, {bulkFailed.length} failed out of {bulkResults.length} selected plans.
            </p>
          </div>
          <div className="actions">
            {bulkFailed.length > 0 ? (
              <button
                type="button"
                className="btn btn--primary btn--sm"
                disabled={retryingFailed}
                onClick={() => void retryFailedBulkItems()}
              >
                {retryingFailed ? "Retrying Failed..." : `Retry Failed (${bulkFailed.length})`}
              </button>
            ) : null}
            <AppLink href="/exceptions" className="btn btn--sm">
              View All Exceptions
            </AppLink>
            <button
              type="button"
              className="btn btn--sm"
              disabled={retryingFailed}
              onClick={() => {
                setBulkResults(null);
                setValidationError("");
                setApiError(null);
                regenerateNames();
              }}
            >
              Create Another Batch
            </button>
          </div>
        </div>

        <div
          className={`banner ${bulkFailed.length === 0 ? "banner--success" : "banner--warning"}`}
          role="status"
          style={{ marginBottom: "0.75rem" }}
        >
          {bulkFailed.length === 0
            ? "All ScheduleException resources were created successfully."
            : "Succeeded exceptions are already active in the cluster. Fix or retry the failed targets below."}
        </div>

        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Target Plan</th>
                <th>Generated Exception</th>
                <th>Result</th>
              </tr>
            </thead>
            <tbody>
              {bulkResults.map((item) => {
                const createdName = item.created?.metadata.name ?? item.request.metadata.name;
                const createdNs = item.created?.metadata.namespace ?? item.request.metadata.namespace;
                const editHref = `/exceptions/${encodeURIComponent(createdNs)}/${encodeURIComponent(createdName)}/edit`;
                return (
                  <tr key={item.planKey}>
                    <td className="mono">
                      {item.planNamespace}/{item.planName}
                    </td>
                    <td className="mono">
                      {item.status === "succeeded" ? (
                        <AppLink href={editHref}>{createdName}</AppLink>
                      ) : (
                        createdName
                      )}
                    </td>
                    <td>
                      {item.status === "succeeded" ? (
                        <span className="tag">Created</span>
                      ) : (
                        <span className="field__hint--error" role="alert">
                          {item.error
                            ? `Error (${item.error.status}): ${item.error.message}`
                            : "Failed to create"}
                        </span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </section>
    ) : null}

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

      {/* Metadata & Target Plan(s) */}
      <section className="panel">
        <div className="panel__header">
          <div>
            <h2 className="section-title" style={{ margin: 0 }}>
              {isEdit
                ? "Exception Identity & Target Plan"
                : isBulkCreate
                  ? "Target Plans & Generated Names"
                  : "Exception Identity & Target Plan"}
            </h2>
            {!isEdit ? (
              <p className="field__hint" style={{ margin: "0.2rem 0 0" }}>
                {isBulkCreate
                  ? "Bulk creation auto-generates unique names (exception-YYYYMMDD-xxxx) for each selected plan. Each exception is placed in its target plan's namespace."
                  : "Choose a target HibernatePlan and enter a name (or click Generate). Selecting multiple plans switches to bulk mode with auto-generated names."}
              </p>
            ) : null}
          </div>
          {isBulkCreate ? (
            <button
              type="button"
              className="btn btn--sm"
              onClick={() => regenerateNames()}
              disabled={submitting}
            >
              Regenerate Names
            </button>
          ) : null}
        </div>

        <fieldset disabled={isReadOnly} style={{ border: "none", padding: 0, margin: 0 }}>
          {isEdit ? (
            <div className="grid-2">
              <label className="field">
                <span className="field__label">Exception Name</span>
                <input
                  type="text"
                  className="input mono"
                  value={name}
                  readOnly
                  disabled
                  required
                />
              </label>

              <label className="field">
                <span className="field__label">Namespace</span>
                <input
                  type="text"
                  className="input mono"
                  value={namespace}
                  readOnly
                  disabled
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
          ) : useManualPlanFallback ? (
            <div className="stack" style={{ gap: "0.85rem" }}>
              {plansRestricted ? (
                <p className="field__hint" style={{ margin: 0 }}>
                  Plan list is unavailable for your role. Enter the target HibernatePlan manually below.
                </p>
              ) : null}
              <div className="grid-2">
                <div className="field">
                  <label className="field__label" htmlFor="exception-name-input">
                    Exception Name
                  </label>
                  <div className="row" style={{ gap: "0.45rem" }}>
                    <input
                      id="exception-name-input"
                      type="text"
                      className="input mono"
                      style={{ flex: 1 }}
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      placeholder="e.g., holiday-override"
                      required
                      data-exception-name="true"
                    />
                    <button
                      type="button"
                      className="btn btn--sm"
                      onClick={() => setName(generateExceptionName())}
                      disabled={isReadOnly || submitting}
                      data-generate-name="true"
                    >
                      Generate
                    </button>
                  </div>
                  <span className="field__hint">
                    Required DNS-1123 name, or click Generate for an{" "}
                    <span className="mono">exception-YYYYMMDD-xxxx</span> name.
                  </span>
                </div>

                <label className="field">
                  <span className="field__label">Target Plan Namespace</span>
                  <input
                    type="text"
                    className="input mono"
                    value={planNamespace}
                    onChange={(e) => {
                      setPlanNamespace(e.target.value);
                      setNamespace(e.target.value);
                    }}
                    placeholder={DEFAULT_NAMESPACE}
                    required
                  />
                </label>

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
              </div>
            </div>
          ) : (
            <div className="stack" style={{ gap: "0.85rem" }}>
              {/* Multi-plan filter controls */}
              <div className="plan-picker__controls">
                <label className="field" style={{ flex: "1 1 14rem" }}>
                  <span className="field__label">Filter Plans (name, namespace, or key=value label)</span>
                  <input
                    type="search"
                    className="input"
                    value={planSearchQuery}
                    onChange={(e) => setPlanSearchQuery(e.target.value)}
                    placeholder="e.g. staging, env=dev, team=platform"
                    data-plan-picker-search="true"
                  />
                </label>

                <label className="field" style={{ flex: "0 1 13rem" }}>
                  <span className="field__label">Namespace</span>
                  <select
                    className="select"
                    value={planNamespaceFilter}
                    onChange={(e) => setPlanNamespaceFilter(e.target.value)}
                    data-plan-picker-namespace="true"
                  >
                    <option value="">All namespaces</option>
                    {planNamespaces.map((ns) => (
                      <option key={ns} value={ns}>
                        {ns}
                      </option>
                    ))}
                  </select>
                </label>

                <div className="plan-picker__bulk-actions">
                  <span className="tag" data-selected-plan-count="true">
                    {selectedPlanKeys.length} selected
                  </span>
                  <button
                    type="button"
                    className="btn btn--sm"
                    disabled={filteredPlans.length === 0}
                    onClick={selectAllMatchingPlans}
                  >
                    Select all matching ({filteredPlans.length})
                  </button>
                  <button
                    type="button"
                    className="btn btn--sm"
                    disabled={selectedPlanKeys.length === 0}
                    onClick={clearSelectedPlans}
                  >
                    Clear
                  </button>
                </div>
              </div>

              {/* Selectable plan list */}
              {!plansLoaded ? (
                <p className="field__hint" style={{ margin: 0 }}>
                  Loading available HibernatePlans...
                </p>
              ) : filteredPlans.length === 0 ? (
                <p className="field__hint" style={{ margin: 0 }}>
                  No plans match your filter. Clear the filter to see all {availablePlans.length} plans.
                </p>
              ) : (
                <div className="plan-picker__list" role="group" aria-label="Target HibernatePlans">
                  {filteredPlans.map((plan) => {
                    const key = makePlanKey(plan.metadata.namespace, plan.metadata.name);
                    const checked = selectedPlanKeys.includes(key);
                    const labels = Object.entries(plan.metadata.labels ?? {}).filter(
                      ([k]) => !k.startsWith("app.kubernetes.io/"),
                    );
                    return (
                      <label
                        key={key}
                        className={`plan-picker__item${checked ? " plan-picker__item--selected" : ""}`}
                      >
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={() => togglePlanSelection(key)}
                        />
                        <div className="plan-picker__item-body">
                          <div className="row" style={{ gap: "0.4rem" }}>
                            <span className="mono" style={{ fontWeight: 600 }}>
                              {plan.metadata.namespace}/{plan.metadata.name}
                            </span>
                            <span className="tag">{plan.spec.schedule.timezone}</span>
                          </div>
                          {labels.length > 0 ? (
                            <div className="row" style={{ gap: "0.3rem", marginTop: "0.2rem" }}>
                              {labels.slice(0, 6).map(([k, v]) => (
                                <span key={k} className="tag plan-picker__label-tag">
                                  {k}={v}
                                </span>
                              ))}
                              {labels.length > 6 ? (
                                <span className="muted" style={{ fontSize: "0.75rem" }}>
                                  +{labels.length - 6} more
                                </span>
                              ) : null}
                            </div>
                          ) : null}
                        </div>
                      </label>
                    );
                  })}
                </div>
              )}

              {/* Single-plan literal editable name (+ Generate) vs Bulk auto-generated names preview */}
              {isBulkCreate ? (
                <div className="generated-names-box" data-generated-names-list="true">
                  <div className="field__label" style={{ marginBottom: "0.2rem" }}>
                    Generated Exception Names ({createTargets.length})
                  </div>
                  <p className="field__hint" style={{ margin: "0 0 0.5rem" }}>
                    Bulk creation auto-generates unique names (exception-YYYYMMDD-xxxx) for each selected plan.
                  </p>
                  <ul className="generated-names-list">
                    {createTargets.map((target) => (
                      <li key={target.key}>
                        <span className="mono" data-generated-name="true">
                          {resolvedNameForTarget(target.key)}
                        </span>
                        <span className="muted">→</span>
                        <span className="mono">
                          {target.namespace}/{target.name}
                        </span>
                        <button
                          type="button"
                          className="btn btn--sm"
                          style={{ marginLeft: "auto" }}
                          aria-label={`Remove ${target.namespace}/${target.name}`}
                          onClick={() => togglePlanSelection(target.key)}
                        >
                          Remove
                        </button>
                      </li>
                    ))}
                  </ul>
                </div>
              ) : (
                <div className="stack" style={{ gap: "0.65rem" }}>
                  {createTargets.length === 1 ? (
                    <div className="row" style={{ gap: "0.5rem" }}>
                      <span className="field__hint">Selected target plan:</span>
                      <span className="tag mono">
                        {createTargets[0].namespace}/{createTargets[0].name}
                      </span>
                      <button
                        type="button"
                        className="btn btn--sm"
                        aria-label={`Remove ${createTargets[0].namespace}/${createTargets[0].name}`}
                        onClick={() => togglePlanSelection(createTargets[0].key)}
                      >
                        Remove
                      </button>
                    </div>
                  ) : null}
                  <div className="field">
                    <label className="field__label" htmlFor="exception-name-input">
                      Exception Name
                    </label>
                    <div className="row" style={{ gap: "0.45rem" }}>
                      <input
                        id="exception-name-input"
                        type="text"
                        className="input mono"
                        style={{ flex: 1 }}
                        value={name}
                        onChange={(e) => setName(e.target.value)}
                        placeholder="e.g., holiday-override"
                        required
                        data-exception-name="true"
                      />
                      <button
                        type="button"
                        className="btn btn--sm"
                        onClick={() => setName(generateExceptionName())}
                        disabled={isReadOnly || submitting}
                        data-generate-name="true"
                      >
                        Generate
                      </button>
                    </div>
                    <span className="field__hint">
                      Required DNS-1123 name, or click Generate for an{" "}
                      <span className="mono">exception-YYYYMMDD-xxxx</span> name. Selecting 2 or more
                      plans switches to auto-generated bulk names.
                    </span>
                  </div>
                </div>
              )}
            </div>
          )}

          {/* Reason & Source / Reference (both create & edit modes) */}
          <div className="grid-2" style={{ marginTop: "1rem" }}>
            <label className="field">
              <span className="field__label">Reason (optional)</span>
              <input
                type="text"
                className="input"
                value={reason}
                onChange={(e) => setReason(e.target.value)}
                placeholder="e.g., Release freeze, Ramadan support, incident mitigation"
                data-exception-reason="true"
              />
              <span className="field__hint">
                Stored in <span className="mono">{EXCEPTION_REASON_ANNOTATION}</span>.
              </span>
            </label>

            <label className="field">
              <span className="field__label">Source / Reference (optional)</span>
              <input
                type="text"
                className="input"
                value={reference}
                onChange={(e) => setReference(e.target.value)}
                placeholder="Email subject or Slack thread link (e.g., https://...)"
                data-exception-reference="true"
              />
              <span className="field__hint">
                Optional email subject, Slack thread link, or ticket URL. Stored in{" "}
                <span className="mono">{EXCEPTION_REFERENCE_ANNOTATION}</span>.
              </span>
            </label>
          </div>
        </fieldset>
      </section>

      {/* Exception Type & Validity */}
      <section className="panel">
        <h2 className="section-title">Exception Behavior & Validity Window</h2>
        {isMultiTimezone ? (
          <div
            className="banner banner--info"
            role="status"
            data-multi-timezone-notice="true"
            style={{ marginBottom: "0.85rem" }}
          >
            <strong>Multiple plan timezones selected ({bulkTz.distinctTimezones.join(", ")}): </strong>
            Validity timestamps are stored in UTC, while exception windows below will be evaluated in
            each target plan&apos;s own timezone.
          </div>
        ) : (
          <p className="zone-note" data-zone-note="true">
            <span>{zoneNote}</span>
            {entryNote ? <span className="zone-note__entry">{entryNote}</span> : null}
          </p>
        )}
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
          {isMultiTimezone
            ? "Windows are entered in each target plan's own timezone because selected plans span multiple timezones."
            : `Windows are typed in ${zoneLabel(entryZones.windows)}. The controller reads them in the plan's timezone, so the console converts them and shows what it will store.`}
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
                      prev.map((item, i) =>
                        i === idx ? moveWindowToPlanZone(item, planTimezone, conversionRefMs) : item,
                      ),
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
          {!isBulkCreate ? (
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
          ) : null}
        </div>

        {isBulkCreate ? (
          <p className="field__hint" style={{ margin: 0 }} data-bulk-overrides-hidden="true">
            Target overrides are only available when targeting a single HibernatePlan, because target
            names differ across plans.
          </p>
        ) : (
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
                      const type =
                        selectedPlan?.spec.targets.find((t) => t.name === ov.targetName.trim())?.type ?? "";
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
        )}
      </section>

      {/* YAML Export Preview */}
      <section className="panel">
        <div className="panel__header" style={{ marginBottom: showYaml ? "0.75rem" : 0 }}>
          <div>
            <h2 className="section-title" style={{ margin: 0 }}>
              GitOps YAML Export
            </h2>
            <p className="field__hint" style={{ margin: "0.2rem 0 0" }}>
              {isBulkCreate
                ? `Generate multi-document Kubernetes ScheduleException manifests for ${createTargets.length} selected plans.`
                : "Generate a clean Kubernetes ScheduleException manifest from this form."}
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
              onClick={() => downloadYamlFile(yamlDownloadName, previewYaml)}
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
            disabled={isReadOnly || validating || submitting}
          >
            {validating
              ? "Validating..."
              : submitting
                ? isEdit
                  ? "Saving Changes..."
                  : isBulkCreate
                    ? `Creating ${createTargets.length} Exceptions...`
                    : "Creating Exception..."
                : isEdit
                  ? "Save ScheduleException"
                  : isBulkCreate
                    ? `Create ${createTargets.length} ScheduleExceptions`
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

    {pendingSubmission ? (() => {
      const first = pendingSubmission.requests[0];
      const count = pendingSubmission.requests.length;
      const isBulk = pendingSubmission.mode === "create-bulk";
      const isEditSubmit = pendingSubmission.mode === "edit";
      const windowsSummary = first.spec.windows
        .map((w) => `${w.start}–${w.end} (${w.daysOfWeek.join(", ")})`)
        .join("; ");
      const tzLabel = pendingSubmission.isMultiTimezone
        ? "each target plan's timezone"
        : pendingSubmission.planTimezone ?? "plan timezone";
      const cleanFromIso = first.spec.validFrom.replace(".000Z", "Z");
      const cleanUntilIso = first.spec.validUntil.replace(".000Z", "Z");
      const reviewItems: ConfirmWriteItem[] = [
        {
          label: "Action",
          value: isEditSubmit
            ? "Update ScheduleException"
            : isBulk
              ? `Create ${count} ScheduleExceptions`
              : "Create ScheduleException",
        },
        ...(!isBulk
          ? [
              {
                label: "Exception",
                value: (
                  <span className="mono">
                    {first.metadata.namespace}/{first.metadata.name}
                  </span>
                ),
              },
              {
                label: "Target plan",
                value: (
                  <span className="mono">
                    {first.spec.planRef.namespace || first.metadata.namespace}/{first.spec.planRef.name}
                  </span>
                ),
              },
            ]
          : []),
        {
          label: "Type",
          value: first.spec.leadTime
            ? `${first.spec.type} (lead time ${first.spec.leadTime})`
            : first.spec.type,
        },
        {
          label: "Validity (UTC)",
          value: (
            <span>
              {formatInTimezone(first.spec.validFrom, "UTC")} →{" "}
              {formatInTimezone(first.spec.validUntil, "UTC")}
              <span className="field__hint mono" style={{ display: "block" }}>
                {cleanFromIso} → {cleanUntilIso}
              </span>
            </span>
          ),
        },
        {
          label: "Windows",
          value: `${windowsSummary} (${tzLabel})`,
        },
        {
          label: "Reason",
          value: pendingSubmission.reason.trim() || <span className="muted">None</span>,
        },
        {
          label: "Source / Reference",
          value: pendingSubmission.reference.trim() || <span className="muted">None</span>,
        },
        ...(!isBulk && first.spec.targetOverrides && first.spec.targetOverrides.length > 0
          ? [
              {
                label: "Target overrides",
                value: first.spec.targetOverrides
                  .map((o) => (o.disabled ? `${o.targetName} (disabled)` : o.targetName))
                  .join(", "),
              },
            ]
          : []),
      ];

      const warnings: string[] = [];
      if (pendingSubmission.isMultiTimezone) {
        warnings.push(
          `Selected plans use different timezones (${pendingSubmission.distinctTimezones.join(", ")}). Exception windows will be evaluated in each target plan's own timezone.`,
        );
      }
      if (pendingSubmission.dropsExecutionOverride) {
        warnings.push(
          `Saving with type "${pendingSubmission.exceptionType}" will remove the existing executionOverride from this exception.`,
        );
      }

      return (
        <ConfirmWriteDialog
          title={
            isEditSubmit
              ? "Confirm ScheduleException updates"
              : isBulk
                ? `Confirm bulk creation (${count} exceptions)`
                : "Confirm ScheduleException creation"
          }
          description={
            isBulk
              ? "Each target plan will receive its own ScheduleException in its namespace."
              : "Review the exception details before applying changes to the cluster."
          }
          items={reviewItems}
          listSection={
            isBulk
              ? {
                  heading: `Generated exceptions → target plans (${count})`,
                  items: pendingSubmission.requests.map((r) => ({
                    primary: r.metadata.name,
                    secondary: `${r.spec.planRef.namespace || r.metadata.namespace}/${r.spec.planRef.name}`,
                  })),
                }
              : undefined
          }
          warnings={warnings}
          confirmLabel={
            isEditSubmit
              ? "Save Changes"
              : isBulk
                ? `Create ${count} Exceptions`
                : "Create ScheduleException"
          }
          busyLabel={
            isEditSubmit
              ? "Saving Changes..."
              : isBulk
                ? `Creating ${count} Exceptions...`
                : "Creating Exception..."
          }
          submitting={submitting}
          error={dialogError || undefined}
          onConfirm={() => void confirmWrite()}
          onCancel={() => {
            setPendingSubmission(null);
            setDialogError("");
          }}
        />
      );
    })() : null}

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
