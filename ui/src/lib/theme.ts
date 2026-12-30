// Appearance mode: the user picks light, dark or system. "System" follows the OS and changes
// with it, so what the page paints is always one of the two resolved themes.
export type ThemePreference = "light" | "dark" | "system";
export type ResolvedTheme = "light" | "dark";

export const THEME_STORAGE_KEY = "hibernator.theme";
export const DEFAULT_THEME_PREFERENCE: ThemePreference = "system";
export const THEME_PREFERENCES: readonly ThemePreference[] = ["system", "light", "dark"];

export function parseThemePreference(value: unknown): ThemePreference {
  return value === "light" || value === "dark" || value === "system" ? value : DEFAULT_THEME_PREFERENCE;
}

export function resolveTheme(preference: ThemePreference, systemPrefersDark: boolean): ResolvedTheme {
  if (preference === "system") {
    return systemPrefersDark ? "dark" : "light";
  }
  return preference;
}

const INLINE_SCRIPT_ESCAPES: Record<string, string> = {
  "<": "\\u003c",
  ">": "\\u003e",
  "/": "\\u002f",
  "\u2028": "\\u2028",
  "\u2029": "\\u2029",
};

// Escapes characters that can terminate an inline <script> tag or break JS string literals.
export function escapeInlineScript(value: string): string {
  return value.replace(/[<>/\u2028\u2029]/g, (ch) => INLINE_SCRIPT_ESCAPES[ch] ?? ch);
}

// Runs in <head> before the first paint, so a dark-mode user never sees a light flash while
// React loads. It must stay self-contained (no imports, no shared names) because it is
// serialized into the page. Keep its storage key and rules in step with the functions above;
// the tests run it against them.
export const THEME_INIT_SCRIPT = `(function(){try{var p=null;try{p=window.localStorage.getItem(${escapeInlineScript(
  JSON.stringify(THEME_STORAGE_KEY),
)});}catch(e){}var d=window.matchMedia("(prefers-color-scheme: dark)").matches;var t=p==="light"||p==="dark"?p:d?"dark":"light";document.documentElement.setAttribute("data-theme",t);}catch(e){document.documentElement.setAttribute("data-theme","light");}})();`;
