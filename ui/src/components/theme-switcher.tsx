"use client";

import { parseThemePreference } from "@/lib/theme";
import { useTheme } from "./theme-context";

export function ThemeSwitcher() {
  const { preference, resolved, setPreference } = useTheme();

  return (
    <label className="tz-switcher" htmlFor="global-theme-mode">
      <span>Theme</span>
      <select
        id="global-theme-mode"
        className="select"
        value={preference}
        onChange={(event) => setPreference(parseThemePreference(event.target.value))}
        title={preference === "system" ? `Following your system (currently ${resolved})` : `Always ${preference}`}
      >
        <option value="system">System</option>
        <option value="light">Light</option>
        <option value="dark">Dark</option>
      </select>
    </label>
  );
}
