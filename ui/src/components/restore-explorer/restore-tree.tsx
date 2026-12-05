"use client";

import { useState } from "react";
import type { RestoreTarget } from "@/lib/api/types";
import {
  filterRestoreTree,
  type ExplorerSelection,
  type ResourceFilter,
} from "@/lib/views/restore-explorer";
import { BADGE_HELP, missedCapturesLabel, missedHelp } from "./badges";

export const NO_ENTRY_MESSAGE = "No restore data yet; it's saved at the next hibernation.";

export const FILTER_OPTIONS: { value: ResourceFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "excluded", label: "Excluded" },
  { value: "stale", label: "Stale" },
  { value: "notLive", label: "Not live" },
];

export interface RestoreTreeProps {
  targets: RestoreTarget[];
  selection: ExplorerSelection;
  onSelect: (selection: ExplorerSelection) => void;
  filter: ResourceFilter;
  query: string;
  /** Targets the plan defines that have no restore entry yet. */
  missingTargets?: string[];
  /** Targets that start collapsed. */
  initiallyCollapsed?: readonly string[];
}

interface ControlsProps {
  filter: ResourceFilter;
  query: string;
  onFilterChange: (filter: ResourceFilter) => void;
  onQueryChange: (query: string) => void;
}

export function RestoreTreeControls({ filter, query, onFilterChange, onQueryChange }: ControlsProps) {
  return (
    <div className="restore-explorer__controls">
      <label className="field restore-explorer__search">
        <span className="sr-only">Search resources</span>
        <input
          type="search"
          className="input"
          placeholder="Search resources…"
          value={query}
          onChange={(e) => onQueryChange(e.target.value)}
        />
      </label>
      <label className="field">
        <span className="sr-only">Show</span>
        <select
          className="select"
          value={filter}
          onChange={(e) => onFilterChange(e.target.value as ResourceFilter)}
        >
          {FILTER_OPTIONS.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      </label>
    </div>
  );
}

/** The targets and their resources. Each row is a button that selects it; selection lives in the URL. */
export function RestoreTree({
  targets,
  selection,
  onSelect,
  filter,
  query,
  missingTargets = [],
  initiallyCollapsed = [],
}: RestoreTreeProps) {
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(() => new Set(initiallyCollapsed));
  const filtering = filter !== "all" || query.trim() !== "";
  const visible = filterRestoreTree(targets, filter, query);
  const inPlan = visible.filter((t) => t.inPlan);
  const notInPlan = visible.filter((t) => !t.inPlan);
  const missing = filtering ? [] : missingTargets;

  const toggle = (name: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(name)) {
        next.delete(name);
      } else {
        next.add(name);
      }
      return next;
    });

  if (visible.length === 0 && missing.length === 0) {
    return (
      <p className="restore-explorer__empty" role="status">
        {filtering ? "No resources match." : NO_ENTRY_MESSAGE}
      </p>
    );
  }

  const renderTarget = (t: RestoreTarget) => {
    // The filter decides which rows exist; the toggle still hides and shows them.
    const open = !collapsed.has(t.target);
    const hasResources = t.resources.length > 0;
    const targetSelected = selection.target === t.target && !selection.resource;
    const listId = `restore-tree-${t.target}`;
    return (
      <li key={t.target} className="restore-tree__target">
        <div className="restore-tree__target-row">
          <button
            type="button"
            className="restore-tree__toggle"
            aria-expanded={open}
            aria-controls={hasResources ? listId : undefined}
            aria-label={`${open ? "Collapse" : "Expand"} ${t.target}`}
            disabled={!hasResources}
            onClick={() => toggle(t.target)}
          >
            <span aria-hidden="true">{open ? "▾" : "▸"}</span>
          </button>
          <button
            type="button"
            className="restore-tree__item restore-tree__item--target"
            aria-current={targetSelected ? "true" : undefined}
            onClick={() => onSelect({ target: t.target })}
          >
            <span className="restore-tree__name mono">{t.target}</span>
            {t.executor ? <span className="tag">{t.executor}</span> : null}
            <span className="restore-tree__count tabular-nums" title="Resources saved for this target">
              {t.resources.length}
            </span>
            {t.restored ? (
              <span className="restore-tree__restored" title={BADGE_HELP.restored}>
                <span aria-hidden="true">✓ </span>Restored
              </span>
            ) : null}
            {t.error ? <span className="tag tag--error">Unreadable</span> : null}
          </button>
        </div>
        {hasResources ? (
          // Stays in the DOM when collapsed so aria-controls always points at it.
          <ul id={listId} className="restore-tree__resources" hidden={!open}>
            {t.resources.map((r) => {
              const selected = selection.target === t.target && selection.resource === r.id;
              return (
                <li key={r.id}>
                  <button
                    type="button"
                    className="restore-tree__item"
                    aria-current={selected ? "true" : undefined}
                    onClick={() => onSelect({ target: t.target, resource: r.id })}
                  >
                    <span className="restore-tree__name mono">{r.id}</span>
                    {r.excluded ? (
                      <span className="restore-tree__marker" title={BADGE_HELP.excluded}>
                        <span aria-hidden="true">⊘</span>
                        <span className="sr-only">Excluded</span>
                      </span>
                    ) : null}
                    {r.staleCount > 0 ? (
                      <span className="restore-tree__stale" title={missedHelp(r.staleCount)}>
                        {missedCapturesLabel(r.staleCount)}
                      </span>
                    ) : null}
                  </button>
                </li>
              );
            })}
          </ul>
        ) : null}
      </li>
    );
  };

  return (
    <nav aria-label="Targets and resources" className="restore-tree">
      {inPlan.length > 0 || missing.length > 0 ? (
        <ul className="restore-tree__list">
          {inPlan.map(renderTarget)}
          {missing.map((name) => (
            <li key={`missing-${name}`} className="restore-tree__target">
              <div className="restore-tree__target-row">
                <span className="restore-tree__name restore-tree__name--missing mono">{name}</span>
              </div>
              <p className="restore-tree__note">{NO_ENTRY_MESSAGE}</p>
            </li>
          ))}
        </ul>
      ) : null}
      {notInPlan.length > 0 ? (
        <>
          <h3 className="restore-tree__group">Not in the plan</h3>
          <ul className="restore-tree__list">{notInPlan.map(renderTarget)}</ul>
        </>
      ) : null}
    </nav>
  );
}
