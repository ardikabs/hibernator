// A form model for executor parameters, built from the JSON Schema that GET /api/v1/executors
// serves (generated from pkg/executorparams). It covers the shapes those structs use, not JSON
// Schema in general. The Go validators stay the authority on what is valid: this module only
// decides how to show and edit the parameters.

export type JsonObject = Record<string, unknown>;

export type FieldKind =
  | "string"
  | "duration"
  | "enum"
  | "integer"
  | "number"
  | "boolean"
  | "stringList"
  | "keyValue"
  | "labelSelector"
  | "tagSelector"
  | "object"
  | "objectList"
  | "unsupported";

export interface ChoiceOption {
  label: string;
  description?: string;
  fields: string[];
  deprecated: boolean;
}

export interface ChoiceGroup {
  label: string;
  options: ChoiceOption[];
}

export interface FieldNode {
  key: string;
  path: string[];
  kind: FieldKind;
  label: string;
  description?: string;
  required: boolean;
  deprecated: boolean;
  enum?: string[];
  minimum?: number;
  maximum?: number;
  maxLength?: number;
  pattern?: string;
  /** Selector widgets: the operators matchExpressions accept. */
  operators?: string[];
  /** Selector widgets: matchLabels or matchTags. */
  mapKey?: string;
  /** Object fields, or the fields of each item of an object list. */
  children?: FieldNode[];
  /** Mutually exclusive field groups of an object. */
  choices?: ChoiceGroup[];
}

export function isPlainObject(value: unknown): value is JsonObject {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

// ---------------------------------------------------------------------------------------------
// Building the model

function resolve(node: unknown, defs: JsonObject): JsonObject {
  if (!isPlainObject(node)) {
    return {};
  }
  let out: JsonObject = {};
  const ref = node.$ref;
  if (typeof ref === "string" && ref.startsWith("#/$defs/")) {
    out = { ...resolve(defs[ref.slice("#/$defs/".length)], defs) };
  }
  if (Array.isArray(node.allOf)) {
    for (const part of node.allOf) {
      out = { ...out, ...resolve(part, defs) };
    }
  }
  for (const [k, v] of Object.entries(node)) {
    if (k !== "$ref" && k !== "allOf") {
      out[k] = v;
    }
  }
  return out;
}

const WORD_OVERRIDES: Record<string, string> = { ids: "IDs", id: "ID", sql: "SQL" };

/** "instanceIds" becomes "Instance IDs". */
export function labelFor(key: string): string {
  const words = key.replace(/([a-z0-9])([A-Z])/g, "$1 $2").split(" ");
  return words
    .map((w, i) => {
      const lower = w.toLowerCase();
      if (WORD_OVERRIDES[lower]) {
        return WORD_OVERRIDES[lower];
      }
      return i === 0 ? lower.charAt(0).toUpperCase() + lower.slice(1) : lower;
    })
    .join(" ");
}

function stringArray(value: unknown): string[] | undefined {
  return Array.isArray(value) && value.every((v) => typeof v === "string") ? (value as string[]) : undefined;
}

function numberOrUndefined(value: unknown): number | undefined {
  return typeof value === "number" ? value : undefined;
}

function classify(schema: JsonObject, defs: JsonObject): FieldKind {
  const widget = schema["x-hibernator-widget"];
  if (widget === "labelSelector" || widget === "tagSelector" || widget === "keyValue") {
    return widget;
  }
  switch (schema.type) {
    case "string":
      if (stringArray(schema.enum)) {
        return "enum";
      }
      return schema["x-hibernator-format"] === "go-duration" ? "duration" : "string";
    case "integer":
      return "integer";
    case "number":
      return "number";
    case "boolean":
      return "boolean";
    case "array": {
      const items = resolve(schema.items, defs);
      if (items.type === "string") {
        return "stringList";
      }
      return items.type === "object" && isPlainObject(items.properties) ? "objectList" : "unsupported";
    }
    case "object":
      if (isPlainObject(schema.properties)) {
        return "object";
      }
      return resolve(schema.additionalProperties, defs).type === "string" ? "keyValue" : "unsupported";
    default:
      return "unsupported";
  }
}

function parseChoices(value: unknown): ChoiceGroup[] | undefined {
  if (!Array.isArray(value)) {
    return undefined;
  }
  const groups: ChoiceGroup[] = [];
  for (const raw of value) {
    if (!isPlainObject(raw) || !Array.isArray(raw.options)) {
      continue;
    }
    groups.push({
      label: typeof raw.label === "string" ? raw.label : "",
      options: raw.options.filter(isPlainObject).map((o) => ({
        label: typeof o.label === "string" ? o.label : "",
        description: typeof o.description === "string" ? o.description : undefined,
        fields: stringArray(o.fields) ?? [],
        deprecated: o.deprecated === true,
      })),
    });
  }
  return groups.length > 0 ? groups : undefined;
}

function objectChildren(schema: JsonObject, path: string[], defs: JsonObject): FieldNode[] {
  const props = isPlainObject(schema.properties) ? schema.properties : {};
  const required = stringArray(schema.required) ?? [];
  return Object.entries(props).map(([key, prop]) => buildNode(key, [...path, key], resolve(prop, defs), required.includes(key), defs));
}

function buildNode(key: string, path: string[], schema: JsonObject, required: boolean, defs: JsonObject): FieldNode {
  const kind = classify(schema, defs);
  const node: FieldNode = {
    key,
    path,
    kind,
    label: labelFor(key),
    description: typeof schema.description === "string" ? schema.description : undefined,
    required,
    deprecated: schema.deprecated === true,
    enum: stringArray(schema.enum),
    minimum: numberOrUndefined(schema.minimum),
    maximum: numberOrUndefined(schema.maximum),
    maxLength: numberOrUndefined(schema.maxLength),
    pattern: typeof schema.pattern === "string" ? schema.pattern : undefined,
  };

  if (kind === "object") {
    node.children = objectChildren(schema, path, defs);
    node.choices = parseChoices(schema["x-hibernator-choices"]);
  } else if (kind === "objectList") {
    node.children = objectChildren(resolve(schema.items, defs), [], defs);
  } else if (kind === "labelSelector" || kind === "tagSelector") {
    const props = isPlainObject(schema.properties) ? schema.properties : {};
    node.mapKey = kind === "labelSelector" ? "matchLabels" : "matchTags";
    const expr = resolve(props.matchExpressions, defs);
    const item = resolve(expr.items, defs);
    const itemProps = isPlainObject(item.properties) ? item.properties : {};
    node.operators = stringArray(resolve(itemProps.operator, defs).enum) ?? [];
  }
  return node;
}

/** Builds the form model of an executor's parameters. The root is an object node with an empty path. */
export function buildModel(schema: unknown): FieldNode {
  const root = isPlainObject(schema) ? schema : {};
  const defs = isPlainObject(root.$defs) ? root.$defs : {};
  return buildNode("", [], resolve(root, defs), false, defs);
}

export function findField(root: FieldNode, dotted: string): FieldNode | undefined {
  let node: FieldNode | undefined = root;
  for (const seg of dotted.split(".")) {
    node = node?.kind === "object" ? node.children?.find((c) => c.key === seg) : undefined;
  }
  return node === root ? undefined : node;
}

// ---------------------------------------------------------------------------------------------
// Values

/** Empty values are left out of the parameters: they mean the same as an absent field. */
export function isEmptyValue(value: unknown): boolean {
  return (
    value === undefined ||
    value === null ||
    value === "" ||
    value === false ||
    (Array.isArray(value) && value.length === 0) ||
    (isPlainObject(value) && Object.keys(value).length === 0)
  );
}

export function getAt(value: unknown, path: readonly string[]): unknown {
  let current = value;
  for (const seg of path) {
    if (!isPlainObject(current)) {
      return undefined;
    }
    current = current[seg];
  }
  return current;
}

/**
 * Returns a copy of `obj` with the value at `path` replaced. An empty value removes the key, and
 * any object on the path it leaves empty. Keys the form doesn't know are kept.
 */
export function setAt(obj: JsonObject, path: readonly string[], value: unknown): JsonObject {
  if (path.length === 0) {
    return isPlainObject(value) ? value : {};
  }
  const [head, ...rest] = path;
  const next: JsonObject = { ...obj };
  const child = rest.length === 0 ? value : setAt(isPlainObject(obj[head]) ? obj[head] : {}, rest, value);
  if (isEmptyValue(child)) {
    delete next[head];
  } else {
    next[head] = child;
  }
  return next;
}

export type ParseResult = { ok: true; value: JsonObject } | { ok: false; error: string };

/** Parses the parameters text. Blank means no parameters. */
export function parseParams(text: string): ParseResult {
  if (text.trim() === "") {
    return { ok: true, value: {} };
  }
  try {
    const parsed: unknown = JSON.parse(text);
    if (!isPlainObject(parsed)) {
      return { ok: false, error: "Parameters must be a JSON object." };
    }
    return { ok: true, value: parsed };
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : "Invalid JSON." };
  }
}

/** Formats parameters as the plan form stores them: indented JSON, or blank for none. */
export function formatParams(value: JsonObject): string {
  return Object.keys(value).length === 0 ? "" : JSON.stringify(value, null, 2);
}

// ---------------------------------------------------------------------------------------------
// Choices

/**
 * Which option of a choice group the values use: the one with the most of its fields set (ties go
 * to the option with fewer fields), else the option that uses no fields, else -1.
 */
export function detectChoice(value: unknown, group: ChoiceGroup): number {
  const obj = isPlainObject(value) ? value : {};
  let best = -1;
  let bestScore = 0;
  group.options.forEach((option, index) => {
    const score = option.fields.filter((f) => !isEmptyValue(obj[f])).length;
    if (
      score > bestScore ||
      (score > 0 && score === bestScore && option.fields.length < group.options[best].fields.length)
    ) {
      best = index;
      bestScore = score;
    }
  });
  if (best >= 0) {
    return best;
  }
  return group.options.findIndex((o) => o.fields.length === 0);
}

/** Switches to option `to`: fields used only by other options are cleared, everything else is kept. */
export function switchChoice(value: unknown, group: ChoiceGroup, to: number): JsonObject {
  const keep = new Set(group.options[to]?.fields ?? []);
  const next: JsonObject = isPlainObject(value) ? { ...value } : {};
  for (const option of group.options) {
    for (const f of option.fields) {
      if (!keep.has(f)) {
        delete next[f];
      }
    }
  }
  return next;
}

// ---------------------------------------------------------------------------------------------
// Checks

const SELECTOR_KEYS: Record<string, string[]> = {
  labelSelector: ["matchLabels", "matchExpressions"],
  tagSelector: ["matchTags", "matchExpressions"],
};

/** Dotted paths of keys the schema doesn't know. They are kept when the form edits the rest. */
export function unknownPaths(root: FieldNode, value: unknown): string[] {
  const out: string[] = [];
  function walk(node: FieldNode, v: unknown, prefix: string) {
    if (!isPlainObject(v)) {
      return;
    }
    if (node.kind === "object") {
      for (const [k, child] of Object.entries(v)) {
        const field = node.children?.find((c) => c.key === k);
        const p = prefix ? `${prefix}.${k}` : k;
        if (!field) {
          out.push(p);
        } else {
          walk(field, child, p);
        }
      }
    } else if (SELECTOR_KEYS[node.kind]) {
      for (const k of Object.keys(v)) {
        if (!SELECTOR_KEYS[node.kind].includes(k)) {
          out.push(`${prefix}.${k}`);
        }
      }
    }
  }
  walk(root, value, "");
  return out;
}

function isStringMap(value: unknown): boolean {
  return isPlainObject(value) && Object.values(value).every((v) => typeof v === "string");
}

function isExpressionList(value: unknown): boolean {
  return (
    Array.isArray(value) &&
    value.every(
      (e) =>
        isPlainObject(e) &&
        typeof e.key === "string" &&
        typeof e.operator === "string" &&
        (e.values === undefined || stringArray(e.values) !== undefined),
    )
  );
}

function fits(node: FieldNode, value: unknown): string[] {
  const here = node.path.join(".");
  if (value === undefined || value === null) {
    return [];
  }
  switch (node.kind) {
    case "string":
    case "duration":
    case "enum":
      return typeof value === "string" ? [] : [here];
    case "integer":
      return Number.isInteger(value) ? [] : [here];
    case "number":
      return typeof value === "number" ? [] : [here];
    case "boolean":
      return typeof value === "boolean" ? [] : [here];
    case "stringList":
      return stringArray(value) ? [] : [here];
    case "keyValue":
      return isStringMap(value) ? [] : [here];
    case "labelSelector":
    case "tagSelector": {
      if (!isPlainObject(value)) {
        return [here];
      }
      const mapOk = value[node.mapKey!] === undefined || isStringMap(value[node.mapKey!]);
      const exprOk = value.matchExpressions === undefined || isExpressionList(value.matchExpressions);
      return mapOk && exprOk ? [] : [here];
    }
    case "object":
      if (!isPlainObject(value)) {
        return [here];
      }
      return (node.children ?? []).flatMap((c) => fits(c, value[c.key]));
    case "objectList":
      if (!Array.isArray(value) || !value.every(isPlainObject)) {
        return [here];
      }
      return value.flatMap((item: JsonObject) =>
        (node.children ?? []).flatMap((c) => (fits(c, item[c.key]).length > 0 ? [here] : [])),
      ).slice(0, 1);
    default:
      return [];
  }
}

/** Paths whose values the form can't show (wrong types). While any exist, use raw JSON. */
export function representProblems(root: FieldNode, value: JsonObject): string[] {
  return fits(root, value);
}

// ---------------------------------------------------------------------------------------------
// Findings

function editablePaths(root: FieldNode): FieldNode[] {
  const out: FieldNode[] = [];
  function walk(node: FieldNode) {
    for (const c of node.children ?? []) {
      out.push(c);
      if (c.kind === "object") {
        walk(c);
      }
    }
  }
  walk(root);
  return out;
}

function indexOfWord(message: string, word: string): number {
  const re = new RegExp(`(?<![\\w.])${word.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(?!\\w)`);
  const m = re.exec(message);
  return m ? m.index : -1;
}

/**
 * The dotted path of the field a validator message is about: the first field it names, by full
 * path or by a field name only one field has. Unknown-field warnings name their key.
 */
export function findingPath(message: string, root: FieldNode): string | undefined {
  const unknown = /unknown parameter "([^"]+)"/.exec(message);
  if (unknown) {
    return unknown[1];
  }
  const fields = editablePaths(root);
  const leafCount = new Map<string, number>();
  for (const f of fields) {
    leafCount.set(f.key, (leafCount.get(f.key) ?? 0) + 1);
  }

  let best: { at: number; length: number; path: string } | undefined;
  for (const f of fields) {
    const full = f.path.join(".");
    const forms = leafCount.get(f.key) === 1 && f.path.length > 1 ? [full, f.key] : [full];
    for (const form of forms) {
      const at = indexOfWord(message, form);
      if (at < 0) {
        continue;
      }
      if (!best || at < best.at || (at === best.at && form.length > best.length)) {
        best = { at, length: form.length, path: full };
      }
    }
  }
  return best?.path;
}
