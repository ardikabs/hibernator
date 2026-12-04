// Line diff of two JSON values, for reviewing a saved-state edit or an import before applying it.

export type DiffLineKind = "same" | "added" | "removed";

export interface DiffLine {
  kind: DiffLineKind;
  text: string;
}

function sortKeys(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value.map(sortKeys);
  }
  if (value && typeof value === "object") {
    // A null-prototype object, so a "__proto__" key is data instead of the prototype setter.
    const out: Record<string, unknown> = Object.create(null);
    for (const key of Object.keys(value).sort()) {
      out[key] = sortKeys((value as Record<string, unknown>)[key]);
    }
    return out;
  }
  return value;
}

/** Pretty-printed JSON with keys sorted at every depth, so key order never shows as a change. */
export function canonicalJson(value: unknown): string {
  return JSON.stringify(sortKeys(value), null, 2) ?? "";
}

function toLines(value: unknown): string[] {
  const text = canonicalJson(value);
  return text === "" ? [] : text.split("\n");
}

/** Line-by-line diff (longest common subsequence). A changed line is a removed line then an added one. */
export function diffJsonLines(before: unknown, after: unknown): DiffLine[] {
  const a = toLines(before);
  const b = toLines(after);

  // Lines shared at both ends are never part of a change, so only the middle needs the LCS table.
  // That keeps memory proportional to the changed lines, not the whole document.
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) {
    start++;
  }
  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }

  const out: DiffLine[] = [];
  for (let k = 0; k < start; k++) {
    out.push({ kind: "same", text: a[k] });
  }
  diffMiddle(a.slice(start, endA), b.slice(start, endB), out);
  for (let k = endA; k < a.length; k++) {
    out.push({ kind: "same", text: a[k] });
  }
  return out;
}

function diffMiddle(a: string[], b: string[], out: DiffLine[]): void {
  // lcs[i][j] is the common length of a[i:] and b[j:].
  const lcs: number[][] = Array.from({ length: a.length + 1 }, () => new Array<number>(b.length + 1).fill(0));
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      lcs[i][j] = a[i] === b[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
    }
  }
  let i = 0;
  let j = 0;
  while (i < a.length && j < b.length) {
    if (a[i] === b[j]) {
      out.push({ kind: "same", text: a[i] });
      i++;
      j++;
    } else if (lcs[i + 1][j] >= lcs[i][j + 1]) {
      out.push({ kind: "removed", text: a[i++] });
    } else {
      out.push({ kind: "added", text: b[j++] });
    }
  }
  while (i < a.length) {
    out.push({ kind: "removed", text: a[i++] });
  }
  while (j < b.length) {
    out.push({ kind: "added", text: b[j++] });
  }
}
