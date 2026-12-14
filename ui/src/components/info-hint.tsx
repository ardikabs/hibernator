"use client";

import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";

const TOOLTIP_WIDTH_PX = 288;
const VIEWPORT_MARGIN_PX = 8;
const TRIGGER_GAP_PX = 6;

export interface InfoHintProps {
  /** Short name of what the hint explains; becomes the trigger's accessible label. */
  label: string;
  children: ReactNode;
}

/**
 * A small (i) trigger that explains a metric on hover, keyboard focus or tap.
 * The tooltip is fixed to the viewport so a scrolling wrapper cannot clip it.
 */
export function InfoHint({ label, children }: InfoHintProps) {
  const id = useId();
  const triggerRef = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const [position, setPosition] = useState<{ top: number; left: number }>({ top: 0, left: 0 });

  const show = useCallback(() => {
    const rect = triggerRef.current?.getBoundingClientRect();
    if (rect) {
      const width = Math.min(TOOLTIP_WIDTH_PX, window.innerWidth - VIEWPORT_MARGIN_PX * 2);
      const centered = rect.left + rect.width / 2 - width / 2;
      const left = Math.max(
        VIEWPORT_MARGIN_PX,
        Math.min(centered, window.innerWidth - width - VIEWPORT_MARGIN_PX),
      );
      setPosition({ top: rect.bottom + TRIGGER_GAP_PX, left });
    }
    setOpen(true);
  }, []);

  const hide = useCallback(() => setOpen(false), []);

  useEffect(() => {
    if (!open) {
      return;
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setOpen(false);
      }
    };
    // The tooltip is positioned once from the trigger, so close it instead of letting it drift.
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("scroll", hide, true);
    window.addEventListener("resize", hide);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("scroll", hide, true);
      window.removeEventListener("resize", hide);
    };
  }, [open, hide]);

  return (
    <span className="info-hint" onMouseEnter={show} onMouseLeave={hide}>
      <button
        ref={triggerRef}
        type="button"
        className="info-hint__trigger"
        aria-label={`About ${label}`}
        aria-describedby={id}
        aria-expanded={open}
        onFocus={show}
        onBlur={hide}
        onClick={() => (open ? hide() : show())}
      >
        <svg aria-hidden="true" focusable="false" viewBox="0 0 16 16" width="14" height="14">
          <circle cx="8" cy="8" r="6.5" fill="none" stroke="currentColor" strokeWidth="1.4" />
          <circle cx="8" cy="4.9" r="0.95" fill="currentColor" />
          <path d="M8 7.3v4.2" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
        </svg>
      </button>
      <span
        id={id}
        role="tooltip"
        className="info-hint__tooltip"
        data-open={open ? "true" : "false"}
        style={{ top: position.top, left: position.left }}
      >
        {children}
      </span>
    </span>
  );
}
