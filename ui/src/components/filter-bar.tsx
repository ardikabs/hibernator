"use client";

import type { ReactNode } from "react";

export interface FilterBarProps {
  label: string;
  children: ReactNode;
  resultCount?: number;
  totalCount?: number;
  hasActiveFilters?: boolean;
  onReset?: () => void;
}

export function FilterBar({
  label,
  children,
  resultCount,
  totalCount,
  hasActiveFilters = false,
  onReset,
}: FilterBarProps) {
  const showCount = typeof resultCount === "number";
  const hasTotal = typeof totalCount === "number";

  return (
    <section className="filter-bar" role="search" aria-label={label}>
      {children}

      {showCount || (hasActiveFilters && onReset) ? (
        <div className="row" style={{ marginLeft: "auto" }}>
          {showCount ? (
            <span className="muted tabular-nums" style={{ fontSize: "0.82rem" }}>
              {hasTotal ? `Showing ${resultCount} of ${totalCount}` : `Showing ${resultCount}`}
            </span>
          ) : null}
          {hasActiveFilters && onReset ? (
            <button type="button" className="btn btn--sm" onClick={onReset}>
              Clear filters
            </button>
          ) : null}
        </div>
      ) : null}
    </section>
  );
}

export interface FilterFieldProps {
  id: string;
  label: string;
  children: ReactNode;
}

export function FilterField({ id, label, children }: FilterFieldProps) {
  return (
    <div className="field">
      <label className="field__label" htmlFor={id}>
        {label}
      </label>
      {children}
    </div>
  );
}
