"use client";

import { useEffect, useId, useMemo, useState } from "react";
import { createBrowserApiClient } from "@/lib/api/client";
import type { ExecutorSummary } from "@/lib/executors/catalog";
import { validateExecutorParams, type ValidationOutcome } from "@/lib/executors/validate";
import { useDebouncedValue, useLatestRequest } from "@/lib/hooks/latest-request";
import {
  buildModel,
  detectChoice,
  findingPath,
  formatParams,
  getAt,
  isEmptyValue,
  isPlainObject,
  parseParams,
  representProblems,
  setAt,
  switchChoice,
  unknownPaths,
  type ChoiceGroup,
  type FieldNode,
  type JsonObject,
} from "@/lib/params/schema";

export interface ParamsEditorProps {
  /** Heading for the editor, e.g. "Parameters". */
  label: string;
  /** The executor type as typed; may not be in the catalog. */
  executorType: string;
  /** The catalog entry, when known. Without a schema the editor offers raw JSON only. */
  executor?: ExecutorSummary;
  /** Parameters as JSON text; blank means none. */
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
  /** Placeholder for raw JSON mode. */
  placeholder?: string;
  /** Shown while there is no executor type. */
  missingTypeHint?: string;
  /**
   * When true, blank or empty-object parameters mean "no override" (inherit base)
   * and are not sent to the executor parameter validator.
   */
  allowEmpty?: boolean;
}

type Findings = Map<string, { errors: string[]; warnings: string[] }>;

const DURATION_HINT = "A duration such as 30s, 10m or 1h30m.";

// The parameters of one target, as a form built from the executor's schema, with a raw JSON
// mode. The form only rewrites the fields it shows, so keys it doesn't know survive edits in
// either mode. Findings come from POST /api/v1/executors/{type}/validate, the same validators the
// admission webhook runs.
export function ParamsEditor({
  label,
  executorType,
  executor,
  value,
  onChange,
  disabled,
  placeholder,
  missingTypeHint = "Pick an executor type to get a form for its parameters.",
  allowEmpty,
}: ParamsEditorProps) {
  const baseId = useId();
  const model = useMemo(() => (executor?.schema ? buildModel(executor.schema) : undefined), [executor?.schema]);
  const parsed = useMemo(() => parseParams(value), [value]);
  const problems = useMemo(
    () => (model && parsed.ok ? representProblems(model, parsed.value) : []),
    [model, parsed],
  );
  const formPossible = Boolean(model) && parsed.ok && problems.length === 0;

  const [rawChosen, setRawChosen] = useState(false);
  const [showDeprecated, setShowDeprecated] = useState(false);
  const [choiceOverrides, setChoiceOverrides] = useState<Record<string, number>>({});
  const raw = rawChosen || !formPossible;

  const validation = useParamsValidation(executor ? executorType.trim() : "", value, allowEmpty);
  const findings = useMemo<Findings>(() => {
    const map: Findings = new Map();
    if (validation?.status !== "done" || !model) {
      return map;
    }
    const add = (message: string, bucket: "errors" | "warnings") => {
      const p = findingPath(message, model) ?? "";
      const entry = map.get(p) ?? { errors: [], warnings: [] };
      entry[bucket].push(message);
      map.set(p, entry);
    };
    validation.result.errors.forEach((m) => add(m, "errors"));
    validation.result.warnings.forEach((m) => add(m, "warnings"));
    return map;
  }, [validation, model]);

  const params: JsonObject = parsed.ok ? parsed.value : {};
  const unknown = model && parsed.ok ? unknownPaths(model, parsed.value) : [];

  function update(path: readonly string[], next: unknown) {
    onChange(formatParams(setAt(params, path, next)));
  }

  const ctx: RenderContext = {
    params,
    update,
    disabled: Boolean(disabled),
    showDeprecated,
    findings,
    choiceIndex(path, group, gi) {
      const key = `${path.join(".")}#${gi}`;
      if (key in choiceOverrides) {
        return choiceOverrides[key];
      }
      const detected = detectChoice(getAt(params, path), group);
      return detected >= 0 ? detected : Math.max(0, group.options.findIndex((o) => !o.deprecated));
    },
    chooseOption(path, group, gi, index) {
      setChoiceOverrides((prev) => ({ ...prev, [`${path.join(".")}#${gi}`]: index }));
      const current = getAt(params, path);
      update(path, switchChoice(current, group, index));
    },
  };

  const rawReason = !model
    ? executor
      ? "This executor's parameter schema isn't available, so parameters are edited as JSON."
      : executorType.trim()
        ? `“${executorType.trim()}” isn't a known executor type, so parameters are edited as JSON.`
        : missingTypeHint
    : !parsed.ok
      ? "Fix the JSON to switch back to the form."
      : problems.length > 0
        ? `The form can't show ${problems.join(", ")} as written, so this stays in JSON.`
        : undefined;

  return (
    <div className="params-editor" role="group" aria-labelledby={`${baseId}-label`}>
      <div className="params-editor__bar">
        <span id={`${baseId}-label`} className="field__label">
          {label}
        </span>
        <div className="row" style={{ gap: "0.75rem" }}>
          {!raw && model && hasDeprecated(model) ? (
            <label className="row params-editor__check">
              <input
                type="checkbox"
                checked={showDeprecated}
                onChange={(e) => setShowDeprecated(e.target.checked)}
              />
              <span>Show deprecated fields</span>
            </label>
          ) : null}
          {model ? (
            <button
              type="button"
              className="btn btn--sm"
              aria-pressed={raw}
              disabled={disabled || (raw && !formPossible)}
              title={raw && !formPossible ? rawReason : undefined}
              onClick={() => {
                if (raw) {
                  setChoiceOverrides({});
                }
                setRawChosen(!raw);
              }}
            >
              {raw ? "Use form" : "Raw JSON"}
            </button>
          ) : null}
        </div>
      </div>

      {raw ? (
        <label className="field">
          <span className="sr-only">{label} as JSON</span>
          <textarea
            className="textarea mono"
            value={value}
            disabled={disabled}
            aria-invalid={!parsed.ok}
            spellCheck={false}
            placeholder={placeholder}
            rows={Math.min(18, Math.max(4, value.split("\n").length + 1))}
            onChange={(e) => onChange(e.target.value)}
          />
          {!parsed.ok ? (
            <span className="field__hint field__hint--error" role="alert">
              {parsed.error}
            </span>
          ) : !formPossible && rawReason ? (
            <span className="field__hint">{rawReason}</span>
          ) : null}
        </label>
      ) : model ? (
        <div className="params-editor__form">
          <ObjectFields node={model} ctx={ctx} />
          {unknown.length > 0 ? (
            <div className="params-editor__unknown">
              <p className="field__hint">
                Kept as written, not shown in the form: <span className="mono">{unknown.join(", ")}</span>. Switch to
                raw JSON to edit {unknown.length === 1 ? "it" : "them"}.
              </p>
              <button
                type="button"
                className="btn btn--sm"
                disabled={disabled}
                onClick={() =>
                  onChange(formatParams(unknown.reduce((acc, p) => setAt(acc, p.split("."), undefined), params)))
                }
              >
                Remove {unknown.length === 1 ? "it" : "them"}
              </button>
            </div>
          ) : null}
        </div>
      ) : null}

      <ValidationSummary validation={validation} />
    </div>
  );
}

function hasDeprecated(node: FieldNode): boolean {
  const inChoices = (node.choices ?? []).some((g) => g.options.some((o) => o.deprecated));
  return inChoices || (node.children ?? []).some((c) => c.deprecated || hasDeprecated(c));
}

// ---------------------------------------------------------------------------------------------
// Validation

// Returns the parsed parameter object to send to the validator, or undefined when
// validation should be skipped (missing type, invalid JSON, or empty with allowEmpty).
export function paramsForValidation(
  type: string,
  text: string,
  allowEmpty?: boolean,
): JsonObject | undefined {
  if (!type.trim()) {
    return undefined;
  }
  const parsed = parseParams(text);
  if (!parsed.ok) {
    return undefined;
  }
  if (allowEmpty && Object.keys(parsed.value).length === 0) {
    return undefined;
  }
  return parsed.value;
}

function useParamsValidation(
  type: string,
  text: string,
  allowEmpty?: boolean,
): ValidationOutcome | { status: "checking" } | undefined {
  const debounced = useDebouncedValue(text, 400);
  const begin = useLatestRequest();
  const [state, setState] = useState<ValidationOutcome | { status: "checking" } | undefined>(undefined);

  useEffect(() => {
    const params = paramsForValidation(type, debounced, allowEmpty);
    if (!params) {
      begin();
      setState(undefined);
      return;
    }
    const signal = begin();
    setState({ status: "checking" });
    validateExecutorParams(createBrowserApiClient(), type, params, signal)
      .then((outcome) => {
        if (!signal.aborted) {
          setState(outcome);
        }
      })
      .catch(() => undefined);
  }, [type, debounced, allowEmpty, begin]);

  return state;
}

function ValidationSummary({ validation }: { validation: ReturnType<typeof useParamsValidation> }) {
  if (!validation) {
    return null;
  }
  if (validation.status === "checking") {
    return (
      <p className="field__hint params-editor__status" aria-live="polite">
        Checking parameters…
      </p>
    );
  }
  if (validation.status === "unavailable") {
    return (
      <p className="field__hint params-editor__status" aria-live="polite">
        Couldn&rsquo;t check these parameters ({validation.message}). The API checks them again when you save.
      </p>
    );
  }
  const { errors, warnings } = validation.result;
  if (errors.length === 0 && warnings.length === 0) {
    return (
      <p className="field__hint params-editor__status params-editor__status--ok" aria-live="polite">
        No problems found.
      </p>
    );
  }
  return (
    <div className="params-editor__findings" aria-live="polite">
      {errors.length > 0 ? (
        <div className="banner banner--error">
          <strong>
            {errors.length === 1 ? "1 problem" : `${errors.length} problems`} to fix before saving
          </strong>
          <ul>
            {errors.map((m) => (
              <li key={m}>{m}</li>
            ))}
          </ul>
        </div>
      ) : null}
      {warnings.length > 0 ? (
        <div className="banner banner--warning">
          <strong>{warnings.length === 1 ? "1 warning" : `${warnings.length} warnings`}, saving is still allowed</strong>
          <ul>
            {warnings.map((m) => (
              <li key={m}>{m}</li>
            ))}
          </ul>
        </div>
      ) : null}
    </div>
  );
}

// ---------------------------------------------------------------------------------------------
// Fields

interface RenderContext {
  params: JsonObject;
  update: (path: readonly string[], next: unknown) => void;
  disabled: boolean;
  showDeprecated: boolean;
  findings: Findings;
  choiceIndex: (path: readonly string[], group: ChoiceGroup, groupIndex: number) => number;
  chooseOption: (path: readonly string[], group: ChoiceGroup, groupIndex: number, index: number) => void;
}

function FieldFindings({ path, ctx }: { path: string; ctx: RenderContext }) {
  const f = ctx.findings.get(path);
  if (!f) {
    return null;
  }
  return (
    <>
      {f.errors.map((m) => (
        <span key={m} className="field__hint field__hint--error">
          {m}
        </span>
      ))}
      {f.warnings.map((m) => (
        <span key={m} className="field__hint field__hint--warn">
          {m}
        </span>
      ))}
    </>
  );
}

function ObjectFields({ node, ctx, value }: { node: FieldNode; ctx: RenderContext; value?: JsonObject }) {
  const obj = value ?? (isPlainObject(getAt(ctx.params, node.path)) ? (getAt(ctx.params, node.path) as JsonObject) : {});
  const hidden = new Set<string>();
  const groups = node.choices ?? [];

  const choiceControls = groups.map((group, gi) => {
    const active = ctx.choiceIndex(node.path, group, gi);
    group.options.forEach((o, i) => {
      if (i !== active) {
        o.fields.forEach((f) => hidden.add(f));
      }
    });
    group.options[active]?.fields.forEach((f) => hidden.delete(f));
    return (
      <ChoiceControl
        key={`${node.path.join(".")}#${gi}`}
        group={group}
        active={active}
        showDeprecated={ctx.showDeprecated}
        disabled={ctx.disabled}
        onChoose={(i) => ctx.chooseOption(node.path, group, gi, i)}
      />
    );
  });

  const visible = (node.children ?? []).filter(
    (c) => !hidden.has(c.key) && (!c.deprecated || ctx.showDeprecated || !isEmptyValue(obj[c.key])),
  );

  return (
    <div className="params-fields">
      {choiceControls}
      {visible.map((child) => (
        <Field key={child.key} node={child} ctx={ctx} value={obj[child.key]} onChange={(v) => ctx.update(child.path, v)} />
      ))}
    </div>
  );
}

function ChoiceControl({
  group,
  active,
  showDeprecated,
  disabled,
  onChoose,
}: {
  group: ChoiceGroup;
  active: number;
  showDeprecated: boolean;
  disabled: boolean;
  onChoose: (index: number) => void;
}) {
  const name = useId();
  const option = group.options[active];
  return (
    <div className="params-choice">
      <fieldset className="segmented params-choice__control" disabled={disabled}>
        <legend className="segmented__legend">{group.label}</legend>
        <div className="segmented__options">
          {group.options.map((o, i) =>
            o.deprecated && !showDeprecated && i !== active ? null : (
              <label key={o.label} className="segmented__option">
                <input type="radio" name={name} checked={i === active} onChange={() => onChoose(i)} />
                <span>
                  {o.label}
                  {o.deprecated ? <span className="params-choice__deprecated"> (deprecated)</span> : null}
                </span>
              </label>
            ),
          )}
        </div>
      </fieldset>
      {option?.description ? <span className="field__hint">{option.description}</span> : null}
    </div>
  );
}

function FieldLabel({ node, htmlFor }: { node: FieldNode; htmlFor?: string }) {
  const text = (
    <>
      {node.label}
      {node.required ? <span className="params-field__req"> (required)</span> : null}
      {node.deprecated ? <span className="tag tag--warn params-field__tag">Deprecated</span> : null}
    </>
  );
  return htmlFor ? (
    <label className="field__label" htmlFor={htmlFor}>
      {text}
    </label>
  ) : (
    <span className="field__label">{text}</span>
  );
}

function Help({ node, extra }: { node: FieldNode; extra?: string }) {
  if (!node.description && !extra) {
    return null;
  }
  return (
    <span className="field__hint">
      {extra ? <span className="params-field__format">{extra} </span> : null}
      {node.description}
    </span>
  );
}

function Field({
  node,
  ctx,
  value,
  onChange,
}: {
  node: FieldNode;
  ctx: RenderContext;
  value: unknown;
  onChange: (next: unknown) => void;
}) {
  const id = useId();
  const path = node.path.join(".");
  const findings = <FieldFindings path={path} ctx={ctx} />;
  const hasError = Boolean(ctx.findings.get(path)?.errors.length);

  switch (node.kind) {
    case "string":
    case "duration": {
      const text = typeof value === "string" ? value : "";
      const badDuration = node.kind === "duration" && text !== "" && node.pattern && !new RegExp(node.pattern).test(text);
      return (
        <div className="field params-field">
          <FieldLabel node={node} htmlFor={id} />
          <input
            id={id}
            type="text"
            className="input"
            value={text}
            disabled={ctx.disabled}
            maxLength={node.maxLength}
            placeholder={node.kind === "duration" ? "e.g. 10m" : undefined}
            // A malformed duration is only hinted at: the validators decide whether it matters.
            aria-invalid={hasError}
            spellCheck={false}
            onChange={(e) => onChange(e.target.value)}
          />
          {badDuration ? (
            <span className="field__hint field__hint--warn">&ldquo;{text}&rdquo; isn&rsquo;t a duration. {DURATION_HINT}</span>
          ) : null}
          <Help node={node} extra={node.kind === "duration" && !badDuration ? DURATION_HINT : undefined} />
          {findings}
        </div>
      );
    }
    case "enum":
      return (
        <div className="field params-field">
          <FieldLabel node={node} htmlFor={id} />
          <select
            id={id}
            className="select"
            value={typeof value === "string" ? value : ""}
            disabled={ctx.disabled}
            aria-invalid={hasError}
            onChange={(e) => onChange(e.target.value)}
          >
            <option value="">Default</option>
            {(node.enum ?? []).map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </select>
          <Help node={node} />
          {findings}
        </div>
      );
    case "integer":
    case "number":
      return (
        <div className="field params-field">
          <FieldLabel node={node} htmlFor={id} />
          <NumberInput id={id} node={node} value={value} disabled={ctx.disabled} invalid={hasError} onChange={onChange} />
          <Help
            node={node}
            extra={
              node.minimum !== undefined && node.maximum !== undefined
                ? `From ${node.minimum} to ${node.maximum}.`
                : undefined
            }
          />
          {findings}
        </div>
      );
    case "boolean":
      return (
        <div className="field params-field params-field--check">
          <label className="row params-editor__check" htmlFor={id}>
            <input
              id={id}
              type="checkbox"
              checked={value === true}
              disabled={ctx.disabled}
              onChange={(e) => onChange(e.target.checked)}
            />
            <span className="field__label">
              {node.label}
              {node.deprecated ? <span className="tag tag--warn params-field__tag">Deprecated</span> : null}
            </span>
          </label>
          <Help node={node} />
          {findings}
        </div>
      );
    case "stringList":
      return (
        <div className="field params-field">
          <FieldLabel node={node} htmlFor={id} />
          <ListInput id={id} value={value} disabled={ctx.disabled} invalid={hasError} onChange={onChange} />
          <Help node={node} extra="One per line." />
          {findings}
        </div>
      );
    case "keyValue":
      return (
        <div className="field params-field">
          <FieldLabel node={node} />
          <KeyValueInput label={node.label} value={value} disabled={ctx.disabled} onChange={onChange} />
          <Help node={node} />
          {findings}
        </div>
      );
    case "labelSelector":
    case "tagSelector":
      return (
        <div className="field params-field">
          <FieldLabel node={node} />
          <SelectorInput node={node} value={value} disabled={ctx.disabled} onChange={onChange} />
          <Help node={node} />
          {findings}
        </div>
      );
    case "object":
      return (
        <details className="params-group" open={node.required || !isEmptyValue(value) || undefined}>
          <summary className="params-group__summary">
            <FieldLabel node={node} />
          </summary>
          {node.description ? <p className="field__hint params-group__desc">{node.description}</p> : null}
          {findings}
          <ObjectFields node={node} ctx={ctx} />
        </details>
      );
    case "objectList":
      return (
        <div className="field params-field">
          <FieldLabel node={node} />
          <ObjectListInput node={node} ctx={ctx} value={value} onChange={onChange} />
          <Help node={node} />
          {findings}
        </div>
      );
    default:
      return (
        <div className="field params-field">
          <FieldLabel node={node} />
          <span className="field__hint">This field can only be edited as raw JSON.</span>
        </div>
      );
  }
}

/** Keeps the typed text while it isn't a number yet, such as "" or "-". */
function NumberInput({
  id,
  node,
  value,
  disabled,
  invalid,
  onChange,
}: {
  id: string;
  node: FieldNode;
  value: unknown;
  disabled: boolean;
  invalid: boolean;
  onChange: (next: unknown) => void;
}) {
  const external = typeof value === "number" ? String(value) : "";
  const [text, setText] = useState(external);
  useEffect(() => {
    if (Number(text) !== Number(external) || (text === "") !== (external === "")) {
      setText(external);
    }
    // Only follow outside changes, not each keystroke.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [external]);
  return (
    <input
      id={id}
      type="number"
      className="input"
      inputMode={node.kind === "integer" ? "numeric" : "decimal"}
      step={node.kind === "integer" ? 1 : "any"}
      min={node.minimum}
      max={node.maximum}
      value={text}
      disabled={disabled}
      aria-invalid={invalid}
      onChange={(e) => {
        setText(e.target.value);
        const n = e.target.value === "" ? undefined : Number(e.target.value);
        onChange(n === undefined || Number.isNaN(n) ? undefined : n);
      }}
    />
  );
}

function toLines(value: unknown): string {
  return Array.isArray(value) ? value.filter((v) => typeof v === "string").join("\n") : "";
}

function fromLines(text: string): string[] {
  return text
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l.length > 0);
}

/** One value per line; blank lines are dropped from the parameters but kept while typing. */
function ListInput({
  id,
  value,
  disabled,
  invalid,
  onChange,
}: {
  id: string;
  value: unknown;
  disabled: boolean;
  invalid: boolean;
  onChange: (next: unknown) => void;
}) {
  const external = toLines(value);
  const [text, setText] = useState(external);
  useEffect(() => {
    if (fromLines(text).join("\n") !== external) {
      setText(external);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [external]);
  return (
    <textarea
      id={id}
      className="textarea mono params-field__list"
      rows={Math.min(8, Math.max(2, text.split("\n").length))}
      value={text}
      disabled={disabled}
      aria-invalid={invalid}
      spellCheck={false}
      onChange={(e) => {
        setText(e.target.value);
        onChange(fromLines(e.target.value));
      }}
    />
  );
}

interface Pair {
  key: string;
  value: string;
}

function toPairs(value: unknown): Pair[] {
  return isPlainObject(value) ? Object.entries(value).map(([key, v]) => ({ key, value: String(v) })) : [];
}

function fromPairs(pairs: Pair[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const p of pairs) {
    const k = p.key.trim();
    if (k) {
      out[k] = p.value;
    }
  }
  return out;
}

/** Key/value rows. Rows without a key are kept on screen but left out of the parameters. */
function KeyValueInput({
  label,
  value,
  disabled,
  onChange,
}: {
  label: string;
  value: unknown;
  disabled: boolean;
  onChange: (next: unknown) => void;
}) {
  const externalKey = JSON.stringify(isPlainObject(value) ? value : {});
  const [rows, setRows] = useState<Pair[]>(() => toPairs(value));
  useEffect(() => {
    if (JSON.stringify(fromPairs(rows)) !== externalKey) {
      setRows(toPairs(JSON.parse(externalKey)));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [externalKey]);

  function commit(next: Pair[]) {
    setRows(next);
    onChange(fromPairs(next));
  }

  return (
    <div className="kv-rows">
      {rows.map((row, i) => (
        <div key={i} className="kv-row">
          <input
            type="text"
            className="input mono"
            aria-label={`${label} key ${i + 1}`}
            placeholder="key"
            value={row.key}
            disabled={disabled}
            spellCheck={false}
            onChange={(e) => commit(rows.map((r, j) => (j === i ? { ...r, key: e.target.value } : r)))}
          />
          <input
            type="text"
            className="input mono"
            aria-label={`${label} value ${i + 1}`}
            placeholder="value"
            value={row.value}
            disabled={disabled}
            spellCheck={false}
            onChange={(e) => commit(rows.map((r, j) => (j === i ? { ...r, value: e.target.value } : r)))}
          />
          <button
            type="button"
            className="btn btn--sm"
            aria-label={`Remove ${label} row ${i + 1}`}
            disabled={disabled}
            onClick={() => commit(rows.filter((_, j) => j !== i))}
          >
            Remove
          </button>
        </div>
      ))}
      <div>
        <button
          type="button"
          className="btn btn--sm"
          disabled={disabled}
          onClick={() => setRows([...rows, { key: "", value: "" }])}
        >
          Add {rows.length === 0 ? "entry" : "another"}
        </button>
      </div>
    </div>
  );
}

interface Expression {
  key: string;
  operator: string;
  values: string;
}

function toExpressions(value: unknown): Expression[] {
  if (!Array.isArray(value)) {
    return [];
  }
  return value.filter(isPlainObject).map((e) => ({
    key: typeof e.key === "string" ? e.key : "",
    operator: typeof e.operator === "string" ? e.operator : "",
    values: Array.isArray(e.values) ? e.values.join(", ") : "",
  }));
}

function fromExpressions(rows: Expression[]): JsonObject[] {
  return rows
    .filter((r) => r.key.trim() !== "")
    .map((r) => {
      const values = r.values
        .split(",")
        .map((v) => v.trim())
        .filter((v) => v !== "");
      return { key: r.key.trim(), operator: r.operator, ...(values.length > 0 ? { values } : {}) };
    });
}

const VALUELESS = new Set(["Exists", "DoesNotExist"]);

/** matchLabels or matchTags, plus matchExpressions with an operator picker. */
function SelectorInput({
  node,
  value,
  disabled,
  onChange,
}: {
  node: FieldNode;
  value: unknown;
  disabled: boolean;
  onChange: (next: unknown) => void;
}) {
  const obj = isPlainObject(value) ? value : {};
  const mapKey = node.mapKey ?? "matchLabels";
  const operators = node.operators ?? [];
  const exprKey = JSON.stringify(obj.matchExpressions ?? []);
  const [rows, setRows] = useState<Expression[]>(() => toExpressions(obj.matchExpressions));
  useEffect(() => {
    if (JSON.stringify(fromExpressions(rows)) !== exprKey) {
      setRows(toExpressions(JSON.parse(exprKey)));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [exprKey]);

  function set(key: string, next: unknown) {
    onChange(setAt(obj, [key], next));
  }

  function commit(next: Expression[]) {
    setRows(next);
    set("matchExpressions", fromExpressions(next));
  }

  return (
    <div className="selector-input">
      <div className="selector-input__part">
        <span className="selector-input__title mono">{mapKey}</span>
        <KeyValueInput label={`${node.label} ${mapKey}`} value={obj[mapKey]} disabled={disabled} onChange={(v) => set(mapKey, v)} />
      </div>
      <div className="selector-input__part">
        <span className="selector-input__title mono">matchExpressions</span>
        <div className="kv-rows">
          {rows.map((row, i) => (
            <div key={i} className="kv-row kv-row--expr">
              <input
                type="text"
                className="input mono"
                aria-label={`${node.label} expression ${i + 1} key`}
                placeholder="key"
                value={row.key}
                disabled={disabled}
                spellCheck={false}
                onChange={(e) => commit(rows.map((r, j) => (j === i ? { ...r, key: e.target.value } : r)))}
              />
              <select
                className="select"
                aria-label={`${node.label} expression ${i + 1} operator`}
                value={row.operator}
                disabled={disabled}
                onChange={(e) =>
                  commit(
                    rows.map((r, j) =>
                      j === i ? { ...r, operator: e.target.value, values: VALUELESS.has(e.target.value) ? "" : r.values } : r,
                    ),
                  )
                }
              >
                {operators.includes(row.operator) ? null : <option value={row.operator}>{row.operator || "Operator"}</option>}
                {operators.map((op) => (
                  <option key={op} value={op}>
                    {op}
                  </option>
                ))}
              </select>
              <input
                type="text"
                className="input mono"
                aria-label={`${node.label} expression ${i + 1} values, comma-separated`}
                placeholder={VALUELESS.has(row.operator) ? "no values" : "value, value"}
                value={row.values}
                disabled={disabled || VALUELESS.has(row.operator)}
                spellCheck={false}
                onChange={(e) => commit(rows.map((r, j) => (j === i ? { ...r, values: e.target.value } : r)))}
              />
              <button
                type="button"
                className="btn btn--sm"
                aria-label={`Remove ${node.label} expression ${i + 1}`}
                disabled={disabled}
                onClick={() => commit(rows.filter((_, j) => j !== i))}
              >
                Remove
              </button>
            </div>
          ))}
          <div>
            <button
              type="button"
              className="btn btn--sm"
              disabled={disabled}
              onClick={() => setRows([...rows, { key: "", operator: operators[0] ?? "In", values: "" }])}
            >
              Add expression
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

/** A list of small objects, such as EKS node groups. */
function ObjectListInput({
  node,
  ctx,
  value,
  onChange,
}: {
  node: FieldNode;
  ctx: RenderContext;
  value: unknown;
  onChange: (next: unknown) => void;
}) {
  const items: JsonObject[] = Array.isArray(value) ? value.filter(isPlainObject) : [];
  const [extra, setExtra] = useState(0);
  const shown: JsonObject[] = [...items, ...Array.from({ length: extra }, () => ({}))];

  function commit(next: JsonObject[]) {
    const kept = next.filter((item) => !isEmptyValue(item));
    setExtra(next.length - kept.length);
    onChange(kept);
  }

  return (
    <div className="kv-rows">
      {shown.map((item, i) => (
        <div key={i} className="object-item">
          <div className="params-fields">
            {(node.children ?? []).map((child) => (
              <Field
                key={child.key}
                node={{ ...child, path: [...node.path, String(i), child.key] }}
                ctx={ctx}
                value={item[child.key]}
                onChange={(v) => commit(shown.map((it, j) => (j === i ? setAt(it, [child.key], v) : it)))}
              />
            ))}
          </div>
          <button
            type="button"
            className="btn btn--sm object-item__remove"
            aria-label={`Remove ${node.label} item ${i + 1}`}
            disabled={ctx.disabled}
            onClick={() => commit(shown.filter((_, j) => j !== i))}
          >
            Remove
          </button>
        </div>
      ))}
      <div>
        <button type="button" className="btn btn--sm" disabled={ctx.disabled} onClick={() => setExtra(extra + 1)}>
          Add {node.label.toLowerCase().replace(/s$/, "")}
        </button>
      </div>
    </div>
  );
}
