import { describe, expect, it } from "vitest";
import { canonicalJson, diffJsonLines } from "@/lib/views/json-diff";

describe("canonicalJson", () => {
  it("sorts keys at every depth", () => {
    expect(canonicalJson({ b: 1, a: { d: 1, c: [{ z: 1, y: 2 }] } })).toBe(
      JSON.stringify({ a: { c: [{ y: 2, z: 1 }], d: 1 }, b: 1 }, null, 2),
    );
  });
});

describe("canonicalJson with a __proto__ key", () => {
  it("keeps the key, which JSON.parse makes an own property", () => {
    const value = JSON.parse('{"b":1,"__proto__":{"x":1}}');
    expect(canonicalJson(value)).toBe('{\n  "__proto__": {\n    "x": 1\n  },\n  "b": 1\n}');
  });

  it("does not turn the key into a prototype", () => {
    const value = JSON.parse('{"__proto__":{"polluted":true}}');
    expect(diffJsonLines(value, {}).some((l) => l.text.includes("__proto__"))).toBe(true);
    expect(diffJsonLines(value, value).every((l) => l.kind === "same")).toBe(true);
  });
});

describe("diffJsonLines", () => {
  it("marks every line same for equal values", () => {
    const lines = diffJsonLines({ replicas: 3 }, { replicas: 3 });
    expect(lines.every((l) => l.kind === "same")).toBe(true);
    expect(lines.map((l) => l.text)).toEqual(["{", '  "replicas": 3', "}"]);
  });

  it("reports no changes when only the key order differs", () => {
    const lines = diffJsonLines({ a: 1, b: { y: 1, x: 2 } }, { b: { x: 2, y: 1 }, a: 1 });
    expect(lines.filter((l) => l.kind !== "same")).toEqual([]);
  });

  it("shows a changed value as a removed line then an added line", () => {
    const lines = diffJsonLines({ replicas: 3, name: "api" }, { replicas: 5, name: "api" });
    expect(lines).toEqual([
      { kind: "same", text: "{" },
      { kind: "same", text: '  "name": "api",' },
      { kind: "removed", text: '  "replicas": 3' },
      { kind: "added", text: '  "replicas": 5' },
      { kind: "same", text: "}" },
    ]);
  });

  it("shows an added field", () => {
    const lines = diffJsonLines({ a: 1 }, { a: 1, b: 2 });
    // The comma added after "a" makes that line differ too.
    expect(lines.filter((l) => l.kind === "added").map((l) => l.text)).toEqual(['  "a": 1,', '  "b": 2']);
    expect(lines.filter((l) => l.kind === "removed").map((l) => l.text)).toEqual(['  "a": 1']);
  });

  it("treats undefined as empty", () => {
    expect(diffJsonLines(undefined, { a: 1 }).every((l) => l.kind === "added")).toBe(true);
    expect(diffJsonLines({ a: 1 }, undefined).every((l) => l.kind === "removed")).toBe(true);
    expect(diffJsonLines(undefined, undefined)).toEqual([]);
  });

  it("diffs a change in the middle of a long document", () => {
    const state = (n: number) => Object.fromEntries(Array.from({ length: 400 }, (_, i) => [`k${String(i).padStart(3, "0")}`, i === 200 ? n : i]));
    const lines = diffJsonLines(state(1), state(2));
    expect(lines).toHaveLength(403);
    expect(lines.filter((l) => l.kind !== "same")).toEqual([
      { kind: "removed", text: '  "k200": 1,' },
      { kind: "added", text: '  "k200": 2,' },
    ]);
    expect(lines[0]).toEqual({ kind: "same", text: "{" });
    expect(lines[lines.length - 1]).toEqual({ kind: "same", text: "}" });
  });

  it("is still a minimal diff once the common ends are trimmed", () => {
    // Lines equal on both ends are matched before the LCS runs. The result must still rebuild both
    // sides and keep as many lines as an LCS over the whole document would (ties may line up differently).
    function lcsLength(a: string[], b: string[]): number {
      const row = new Array<number>(b.length + 1).fill(0);
      for (let i = a.length - 1; i >= 0; i--) {
        let diagonal = 0;
        for (let j = b.length - 1; j >= 0; j--) {
          const above = row[j];
          row[j] = a[i] === b[j] ? diagonal + 1 : Math.max(row[j], row[j + 1]);
          diagonal = above;
        }
      }
      return row[0];
    }

    let seed = 7;
    const next = (n: number) => {
      seed = (seed * 1103515245 + 12345) & 0x7fffffff;
      return seed % n;
    };
    const randomList = () => Array.from({ length: next(7) }, () => "abc"[next(3)]);
    for (let n = 0; n < 300; n++) {
      const x = randomList();
      const y = randomList();
      const lines = diffJsonLines(x, y);
      const xs = canonicalJson(x).split("\n");
      const ys = canonicalJson(y).split("\n");
      expect(lines.filter((l) => l.kind !== "added").map((l) => l.text)).toEqual(xs);
      expect(lines.filter((l) => l.kind !== "removed").map((l) => l.text)).toEqual(ys);
      expect(lines.filter((l) => l.kind === "same")).toHaveLength(lcsLength(xs, ys));
    }
  });
});
