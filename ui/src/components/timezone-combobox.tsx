"use client";

import { useCallback } from "react";
import {
  formatOffset,
  isValidTimezone,
  listTimezones,
  offsetMinutes,
  searchTimezones,
} from "@/lib/forms/timezones";
import { Combobox, type ComboboxOption } from "./combobox";

export interface TimezoneComboboxProps {
  label: string;
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
  hint?: string;
}

function toOption(tz: string, now: number): ComboboxOption {
  return { value: tz, meta: formatOffset(offsetMinutes(tz, now)) };
}

// A Combobox over IANA zones. There are hundreds, so opening it lists the common zones (with the
// current one first) and typing searches all of them. Anything the browser doesn't know is
// flagged, but can still be typed.
export function TimezoneCombobox({ label, value, onChange, disabled, hint }: TimezoneComboboxProps) {
  const trimmed = value.trim();
  const getOptions = useCallback(
    (query: string | null) => {
      const now = Date.now();
      const zones = listTimezones();
      if (query === null || query.trim() === trimmed) {
        const common = searchTimezones("", zones);
        const start = isValidTimezone(trimmed) && !common.includes(trimmed) ? [trimmed, ...common] : common;
        return start.map((tz) => toOption(tz, now));
      }
      return searchTimezones(query, zones).map((tz) => toOption(tz, now));
    },
    [trimmed],
  );

  const error =
    trimmed.length === 0
      ? "Pick a timezone."
      : !isValidTimezone(trimmed)
        ? `“${trimmed}” is not a timezone this browser knows. Pick one from the list.`
        : undefined;

  return (
    <Combobox
      label={label}
      value={value}
      onChange={onChange}
      options={[]}
      getOptions={getOptions}
      disabled={disabled}
      hint={hint}
      error={error}
      placeholder="Type a city or region, e.g. Jakarta"
      selectOnFocus
    />
  );
}
