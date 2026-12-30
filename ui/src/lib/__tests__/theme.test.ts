import { describe, expect, it } from "vitest";
import {
  escapeInlineScript,
  parseThemePreference,
  resolveTheme,
  THEME_INIT_SCRIPT,
  THEME_PREFERENCES,
  THEME_STORAGE_KEY,
  type ThemePreference,
} from "../theme";

describe("parseThemePreference", () => {
  it("accepts the three modes", () => {
    for (const mode of THEME_PREFERENCES) {
      expect(parseThemePreference(mode)).toBe(mode);
    }
  });

  it.each([null, undefined, "", "Dark", "auto", 1, {}])("falls back to system for %j", (value) => {
    expect(parseThemePreference(value)).toBe("system");
  });
});

describe("resolveTheme", () => {
  it("follows the OS only in system mode", () => {
    expect(resolveTheme("system", true)).toBe("dark");
    expect(resolveTheme("system", false)).toBe("light");
    expect(resolveTheme("light", true)).toBe("light");
    expect(resolveTheme("dark", false)).toBe("dark");
  });
});

describe("escapeInlineScript", () => {
  it("escapes characters dangerous for inline script parsing", () => {
    const raw = "</script><img src=x>\u2028\u2029";
    const escaped = escapeInlineScript(JSON.stringify(raw));

    expect(escaped).toBe('"\\u003c\\u002fscript\\u003e\\u003cimg src=x\\u003e\\u2028\\u2029"');
    expect(escaped).not.toMatch(/[<>/\u2028\u2029]/);
    expect(new Function(`return ${escaped}`)()).toBe(raw);
  });
});

// Runs the real pre-paint script against a stand-in window and document.
function runInitScript(opts: { stored?: string | null; systemDark: boolean; storageThrows?: boolean }): string | null {
  const attrs = new Map<string, string>();
  const fakeWindow = {
    localStorage: {
      getItem(key: string) {
        if (opts.storageThrows) {
          throw new Error("storage blocked");
        }
        return key === THEME_STORAGE_KEY ? (opts.stored ?? null) : null;
      },
    },
    matchMedia: (query: string) => ({ matches: query.includes("dark") && opts.systemDark }),
  };
  const fakeDocument = {
    documentElement: { setAttribute: (name: string, value: string) => attrs.set(name, value) },
  };
  new Function("window", "document", THEME_INIT_SCRIPT)(fakeWindow, fakeDocument);
  return attrs.get("data-theme") ?? null;
}

describe("THEME_INIT_SCRIPT", () => {
  const cases: Array<{ stored: string | null; systemDark: boolean }> = [];
  for (const stored of [null, "system", "light", "dark", "junk"]) {
    for (const systemDark of [false, true]) {
      cases.push({ stored, systemDark });
    }
  }

  it.each(cases)("agrees with resolveTheme for stored=$stored systemDark=$systemDark", ({ stored, systemDark }) => {
    const preference: ThemePreference = parseThemePreference(stored);
    expect(runInitScript({ stored, systemDark })).toBe(resolveTheme(preference, systemDark));
  });

  it("still picks the OS theme when storage is blocked", () => {
    expect(runInitScript({ systemDark: true, storageThrows: true })).toBe("dark");
    expect(runInitScript({ systemDark: false, storageThrows: true })).toBe("light");
  });

  it("falls back to light if matchMedia is missing", () => {
    const attrs = new Map<string, string>();
    new Function("window", "document", THEME_INIT_SCRIPT)(
      { localStorage: { getItem: () => null } },
      { documentElement: { setAttribute: (n: string, v: string) => attrs.set(n, v) } },
    );
    expect(attrs.get("data-theme")).toBe("light");
  });
});
