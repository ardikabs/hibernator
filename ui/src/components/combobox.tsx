"use client";

import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { filterComboboxOptions, moveActive, type ComboboxOption } from "@/lib/forms/combobox";

export type { ComboboxOption } from "@/lib/forms/combobox";

export interface ComboboxProps {
  label: string;
  value: string;
  onChange: (value: string) => void;
  options: readonly ComboboxOption[];
  /**
   * Replaces the default filtering. Receives null until the person types after opening, when
   * the list should show everything (or a useful starting set, for very long lists).
   */
  getOptions?: (query: string | null) => ComboboxOption[];
  disabled?: boolean;
  placeholder?: string;
  hint?: string;
  /** An error for the current value. Marks the input invalid. */
  error?: string;
  /** Select the text on focus, so typing replaces it. */
  selectOnFocus?: boolean;
  /**
   * Pick-one mode, for choosing among options that come from live data. The input shows the
   * chosen option's label, typing only narrows the list, and `onChange` fires only when an option
   * is picked, so half-typed text is never a value. Blurring puts the chosen label back.
   */
  strict?: boolean;
}

// WAI-ARIA 1.2 combobox with a list popup. Typing filters the list; opening it with a click,
// ArrowDown or the toggle button lists every option, even when the input already holds one.
// The arrow keys move through enabled options, Enter picks, Escape closes. The value is
// whatever is typed, so a value missing from the list can still be entered.
export function Combobox({
  label,
  value,
  onChange,
  options,
  getOptions,
  disabled,
  placeholder,
  hint,
  error,
  selectOnFocus,
  strict,
}: ComboboxProps) {
  const baseId = useId();
  const inputId = `${baseId}-input`;
  const listId = `${baseId}-list`;
  const errorId = `${baseId}-error`;
  const hintId = `${baseId}-hint`;
  const noteId = `${baseId}-note`;

  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState<string | null>(null);
  const [active, setActive] = useState(-1);
  const listRef = useRef<HTMLUListElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const shown = useMemo(
    () => (getOptions ? getOptions(query) : filterComboboxOptions(options, query)),
    [getOptions, options, query],
  );
  const selected = options.find((o) => o.value === value.trim());
  const inputValue = strict ? (query ?? (selected ? (selected.label ?? selected.value) : value)) : value;

  useEffect(() => {
    if (!open || active < 0) {
      return;
    }
    const element = listRef.current?.querySelector<HTMLElement>(`[data-index="${active}"]`);
    element?.scrollIntoView({ block: "nearest" });
  }, [open, active]);

  function openAll(activeIndex = -1) {
    setQuery(null);
    setOpen(true);
    setActive(activeIndex);
  }

  function close() {
    setOpen(false);
    setActive(-1);
    setQuery(null);
  }

  function choose(option: ComboboxOption) {
    if (option.disabled) {
      return;
    }
    onChange(option.value);
    close();
  }

  function onKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    switch (event.key) {
      case "ArrowDown":
        event.preventDefault();
        if (!open) {
          // Start on the current value, so Enter keeps it and the arrows move from it.
          const all = getOptions ? getOptions(null) : filterComboboxOptions(options, null);
          const current = all.findIndex((o) => o.value === value.trim() && !o.disabled);
          openAll(event.altKey ? -1 : current >= 0 ? current : moveActive(all, -1, 1));
          return;
        }
        setActive((prev) => moveActive(shown, prev, 1));
        return;
      case "ArrowUp":
        event.preventDefault();
        if (!open) {
          const all = getOptions ? getOptions(null) : filterComboboxOptions(options, null);
          openAll(moveActive(all, -1, -1));
          return;
        }
        setActive((prev) => moveActive(shown, prev, -1));
        return;
      case "Enter":
        if (open && active >= 0 && shown[active]) {
          event.preventDefault();
          choose(shown[active]);
        }
        return;
      case "Escape":
        if (open) {
          event.preventDefault();
          close();
        }
        return;
      case "Tab":
        close();
        return;
      default:
        return;
    }
  }

  const describedBy =
    [hint ? hintId : null, selected?.note ? noteId : null, error ? errorId : null].filter(Boolean).join(" ") ||
    undefined;
  const expanded = open && shown.length > 0 && !disabled;
  const noMatches = Boolean(strict) && open && !disabled && query !== null && shown.length === 0;

  return (
    <div className="field combobox">
      <label className="field__label" htmlFor={inputId}>
        {label}
      </label>
      <div className="combobox__control">
        <input
          ref={inputRef}
          id={inputId}
          type="text"
          className="input"
          role="combobox"
          aria-autocomplete="list"
          aria-expanded={expanded}
          aria-controls={listId}
          aria-activedescendant={expanded && active >= 0 ? `${listId}-${active}` : undefined}
          aria-invalid={Boolean(error)}
          aria-describedby={describedBy}
          autoComplete="off"
          spellCheck={false}
          value={inputValue}
          disabled={disabled}
          placeholder={placeholder}
          onChange={(event) => {
            if (!strict) {
              onChange(event.target.value);
            }
            setQuery(event.target.value);
            setOpen(true);
            setActive(0);
          }}
          onFocus={(event) => {
            if (selectOnFocus || strict) {
              event.target.select();
            }
            openAll();
          }}
          onClick={() => {
            if (!open) {
              openAll();
            }
          }}
          onBlur={close}
          onKeyDown={onKeyDown}
        />
        <button
          type="button"
          className="combobox__toggle"
          tabIndex={-1}
          aria-label={`Show all ${label} options`}
          aria-controls={listId}
          aria-expanded={expanded}
          disabled={disabled}
          // Keep focus in the input so the list does not close before the click lands.
          onMouseDown={(event) => event.preventDefault()}
          onClick={() => {
            if (expanded) {
              close();
            } else {
              inputRef.current?.focus();
              openAll();
            }
          }}
        >
          <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
            <path d="M4 6l4 4 4-4" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        </button>
        <ul
          id={listId}
          ref={listRef}
          role="listbox"
          aria-label={`${label} suggestions`}
          className="combobox__list"
          hidden={!expanded && !noMatches}
        >
          {noMatches ? (
            <li role="presentation" className="combobox__empty">
              No {label.toLowerCase()} matches &ldquo;{query}&rdquo;
            </li>
          ) : null}
          {shown.map((option, index) => (
            <li
              key={option.value}
              id={`${listId}-${index}`}
              data-index={index}
              role="option"
              aria-selected={index === active}
              aria-disabled={option.disabled || undefined}
              data-current={option.value === value.trim() || undefined}
              className="combobox__option"
              onMouseDown={(event) => event.preventDefault()}
              onMouseEnter={() => {
                if (!option.disabled) {
                  setActive(index);
                }
              }}
              onClick={() => choose(option)}
            >
              <span className="combobox__text">
                <span className="combobox__name">{option.label ?? option.value}</span>
                {option.description ? <span className="combobox__desc">{option.description}</span> : null}
                {option.note ? <span className="combobox__note">{option.note}</span> : null}
              </span>
              {option.meta ? <span className="combobox__meta tabular-nums">{option.meta}</span> : null}
            </li>
          ))}
        </ul>
      </div>
      {hint ? (
        <span id={hintId} className="field__hint">
          {hint}
        </span>
      ) : null}
      {selected?.note ? (
        <span id={noteId} className="field__hint field__hint--warn">
          {selected.note}
        </span>
      ) : null}
      {error ? (
        <span id={errorId} className="field__hint field__hint--error" role="alert">
          {error}
        </span>
      ) : null}
    </div>
  );
}
