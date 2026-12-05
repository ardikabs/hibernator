"use client";

import { useCallback, useEffect, useId, useRef, useState, type CSSProperties, type KeyboardEvent } from "react";
import type { RestoreChangeAvailability } from "@/lib/views/restore-explorer";

interface ChangeButtonProps {
  label: string;
  availability: RestoreChangeAvailability;
  onClick: () => void;
  danger?: boolean;
}

/** A change button; while changes are refused it stays visible, disabled, with the reason as hover text. */
function ChangeButton({ label, availability, onClick, danger }: ChangeButtonProps) {
  return (
    <button
      type="button"
      className={danger ? "btn btn--danger btn--sm" : "btn btn--sm"}
      disabled={!availability.allowed}
      title={availability.reason}
      onClick={onClick}
    >
      {label}
    </button>
  );
}

/**
 * A ⋯ button holding the rarely used, destructive resource actions. Same look and keys as the plan
 * actions menu: Escape and outside clicks close it and focus returns to the button.
 */
function ResourceMoreMenu({ availability, onRemove }: { availability: RestoreChangeAvailability; onRemove: () => void }) {
  const [open, setOpen] = useState(false);
  const [menuStyle, setMenuStyle] = useState<CSSProperties>({});
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const menuId = useId();

  const close = useCallback((refocus: boolean) => {
    setOpen(false);
    if (refocus) {
      buttonRef.current?.focus();
    }
  }, []);

  useEffect(() => {
    if (!open) {
      return;
    }
    const rect = buttonRef.current?.getBoundingClientRect();
    if (rect) {
      const below = window.innerHeight - rect.bottom;
      const style: CSSProperties = { right: Math.max(8, window.innerWidth - rect.right) };
      if (below < 120 && rect.top > below) {
        style.bottom = window.innerHeight - rect.top + 4;
      } else {
        style.top = rect.bottom + 4;
      }
      setMenuStyle(style);
    }
    menuRef.current?.querySelector<HTMLButtonElement>("[role=menuitem]")?.focus();
    const onPointerDown = (event: PointerEvent) => {
      const node = event.target as Node;
      if (!menuRef.current?.contains(node) && !buttonRef.current?.contains(node)) {
        close(false);
      }
    };
    const onViewportChange = () => close(false);
    document.addEventListener("pointerdown", onPointerDown);
    window.addEventListener("resize", onViewportChange);
    window.addEventListener("scroll", onViewportChange, true);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("resize", onViewportChange);
      window.removeEventListener("scroll", onViewportChange, true);
    };
  }, [open, close]);

  function onMenuKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === "Escape") {
      event.preventDefault();
      close(true);
    } else if (event.key === "Tab") {
      close(false);
    }
  }

  return (
    <div className="action-menu">
      <button
        ref={buttonRef}
        type="button"
        className="btn btn--sm action-menu__trigger"
        title={availability.reason ?? "More actions"}
        disabled={!availability.allowed}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        onClick={() => setOpen((prev) => !prev)}
        onKeyDown={(event) => {
          if (event.key === "ArrowDown" && !open) {
            event.preventDefault();
            setOpen(true);
          }
        }}
      >
        <svg aria-hidden="true" viewBox="0 0 16 16" width="16" height="16" fill="currentColor">
          <circle cx="3" cy="8" r="1.5" />
          <circle cx="8" cy="8" r="1.5" />
          <circle cx="13" cy="8" r="1.5" />
        </svg>
        <span className="sr-only">More actions for this resource</span>
      </button>
      {open ? (
        <div
          ref={menuRef}
          id={menuId}
          role="menu"
          aria-label="More resource actions"
          className="action-menu__list"
          style={menuStyle}
          onKeyDown={onMenuKeyDown}
        >
          <button
            type="button"
            role="menuitem"
            tabIndex={-1}
            className="action-menu__item"
            onClick={() => {
              close(true);
              onRemove();
            }}
          >
            <span className="action-menu__label">Remove from restore data</span>
            <span className="action-menu__hint">Deletes this resource&apos;s saved state and status.</span>
          </button>
        </div>
      ) : null}
    </div>
  );
}

export interface ResourceActionsProps {
  availability: RestoreChangeAvailability;
  /** Entries for targets the plan no longer has only offer Remove. */
  targetInPlan: boolean;
  excluded: boolean;
  onToggleExcluded: () => void;
  onEditState: () => void;
  onRemove: () => void;
}

/** Buttons under a selected resource. The page renders them only for people who can change restore data. */
export function ResourceActions({
  availability,
  targetInPlan,
  excluded,
  onToggleExcluded,
  onEditState,
  onRemove,
}: ResourceActionsProps) {
  return (
    <>
      {targetInPlan ? (
        <>
          <ChangeButton
            label={excluded ? "Include in next wakeup" : "Exclude from next wakeup"}
            availability={availability}
            onClick={onToggleExcluded}
          />
          <ChangeButton label="Edit state" availability={availability} onClick={onEditState} />
        </>
      ) : null}
      <ResourceMoreMenu availability={availability} onRemove={onRemove} />
    </>
  );
}

export interface TargetActionsProps {
  canUpdate: boolean;
  availability: RestoreChangeAvailability;
  targetInPlan: boolean;
  hasResources: boolean;
  onExport: () => void;
  onImport: () => void;
  onChoose: () => void;
}

/** Buttons under a selected target. Export only reads, so everyone who can see the page gets it. */
export function TargetActions({
  canUpdate,
  availability,
  targetInPlan,
  hasResources,
  onExport,
  onImport,
  onChoose,
}: TargetActionsProps) {
  return (
    <>
      <button type="button" className="btn btn--sm" onClick={onExport}>
        Export
      </button>
      {canUpdate && targetInPlan ? (
        <>
          <ChangeButton label="Import" availability={availability} onClick={onImport} />
          {hasResources ? (
            <ChangeButton label="Choose resources for next wakeup" availability={availability} onClick={onChoose} />
          ) : null}
        </>
      ) : null}
    </>
  );
}
