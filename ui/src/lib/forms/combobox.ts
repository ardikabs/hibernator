// Option filtering and keyboard movement for the Combobox component, kept free of React so it
// can be tested directly.

export interface ComboboxOption {
  /** What the input holds when this option is picked. */
  value: string;
  /** Display name; defaults to the value. */
  label?: string;
  /** One line under the name. */
  description?: string;
  /** Short text on the right, such as a UTC offset. */
  meta?: string;
  /** A caution shown with the option, such as "Needs a K8SCluster connector". It stays pickable. */
  note?: string;
  /** Shown but not pickable. */
  disabled?: boolean;
}

function normalize(text: string): string {
  return text.trim().toLowerCase();
}

/**
 * Options to show for what the person has typed. `query` is null until they type after opening,
 * and then every option is listed. Text that names an option exactly also lists every option, so
 * re-opening a filled combobox never hides the alternatives.
 */
export function filterComboboxOptions(options: readonly ComboboxOption[], query: string | null): ComboboxOption[] {
  const q = query === null ? "" : normalize(query);
  if (!q || options.some((o) => normalize(o.value) === q || normalize(o.label ?? "") === q)) {
    return [...options];
  }

  const tiers: ComboboxOption[][] = [[], [], []];
  for (const option of options) {
    const names = [normalize(option.value), normalize(option.label ?? "")];
    if (names.some((n) => n.startsWith(q))) {
      tiers[0].push(option);
    } else if (names.some((n) => n.includes(q))) {
      tiers[1].push(option);
    } else if (normalize(option.description ?? "").includes(q)) {
      tiers[2].push(option);
    }
  }
  return tiers.flat();
}

/** The next enabled option index from `current`, moving by `step` (1 or -1) and wrapping. */
export function moveActive(options: readonly ComboboxOption[], current: number, step: 1 | -1): number {
  const n = options.length;
  if (n === 0) {
    return -1;
  }
  let index = current < 0 ? (step === 1 ? -1 : n) : current;
  for (let tries = 0; tries < n; tries += 1) {
    index = (index + step + n) % n;
    if (!options[index].disabled) {
      return index;
    }
  }
  return -1;
}

/**
 * Options for a filter over live data: an "all" entry with the empty value, then one per value.
 * Callers pass values already sorted and de-duplicated.
 */
export function facetOptions(values: readonly string[], allLabel: string): ComboboxOption[] {
  return [{ value: "", label: allLabel }, ...values.map((value) => ({ value }))];
}
