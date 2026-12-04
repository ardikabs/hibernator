"use client";

import { THEME_PREFERENCES, type ThemePreference } from "@/lib/theme";
import { useTheme } from "./theme-context";

const LABELS: Record<ThemePreference, string> = {
  system: "System",
  light: "Light",
  dark: "Dark",
};

// A radio group, so arrow keys move between the three modes and screen readers announce
// which one is on.
export function ThemeSwitcher() {
  const { preference, resolved, setPreference } = useTheme();

  return (
    <fieldset className="segmented">
      <legend className="segmented__legend">Appearance</legend>
      <div className="segmented__options">
        {THEME_PREFERENCES.map((mode) => (
          <label
            key={mode}
            className="segmented__option"
            title={mode === "system" ? `Follow your device (now ${resolved})` : undefined}
          >
            <input
              type="radio"
              name="appearance"
              value={mode}
              checked={preference === mode}
              onChange={() => setPreference(mode)}
            />
            <span>{LABELS[mode]}</span>
          </label>
        ))}
      </div>
    </fieldset>
  );
}
