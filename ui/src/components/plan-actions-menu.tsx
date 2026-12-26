"use client";

import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type CSSProperties,
  type FormEvent,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import { createBrowserApiClient } from "@/lib/api/client";
import {
  parseApiError,
  type OverridePhaseTarget,
  type ParsedApiError,
  type PlanAction,
  type PlanActionResponse,
} from "@/lib/api/types";
import { resolveEntryZones } from "@/lib/forms/exception-zones";
import { instantToZonedWall } from "@/lib/forms/zoned-time";
import {
  availablePlanActions,
  buildPlanActionRequest,
  describePlanActionResult,
  describeRevertPostOutcome,
  MAX_SUSPEND_REASON,
  planActionPermissions,
  suspendPresets,
  type DeadlineDraft,
  type PlanActionContext,
  type PlanActionOption,
} from "@/lib/views/plan-actions";
import { useCurrentUser } from "@/lib/auth/use-current-user";
import { useTimezonePreference } from "./timezone-context";
import { formatInTimezone } from "./timezone-timestamp";

export { useCurrentUser };

export interface PlanActionsMenuProps {
  namespace: string;
  name: string;
  planTimezone: string;
  context: PlanActionContext;
  /** Called after the API accepted an action. The plan itself refreshes through fleet events. */
  onApplied: (result: PlanActionResponse) => void;
  size?: "sm" | "md";
}

/**
 * A compact ⋯ button listing the manual actions valid for the plan's state that the
 * user may run. Each opens a small confirm dialog. Renders nothing when no action applies.
 */
export function PlanActionsMenu({ namespace, name, planTimezone, context, onApplied, size = "sm" }: PlanActionsMenuProps) {
  const me = useCurrentUser();
  const options = availablePlanActions(context, planActionPermissions(me));
  const [open, setOpen] = useState(false);
  const [menuStyle, setMenuStyle] = useState<CSSProperties>({});
  const [chosen, setChosen] = useState<PlanActionOption | null>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const menuId = useId();

  const close = useCallback((refocus: boolean) => {
    setOpen(false);
    if (refocus) {
      buttonRef.current?.focus();
    }
  }, []);

  // The menu is fixed to the viewport, so table wrappers that scroll horizontally do not clip it.
  const place = useCallback(() => {
    const rect = buttonRef.current?.getBoundingClientRect();
    if (!rect) {
      return;
    }
    const below = window.innerHeight - rect.bottom;
    const style: CSSProperties = { right: Math.max(8, window.innerWidth - rect.right) };
    if (below < 240 && rect.top > below) {
      style.bottom = window.innerHeight - rect.top + 4;
    } else {
      style.top = rect.bottom + 4;
    }
    setMenuStyle(style);
  }, []);

  useEffect(() => {
    if (!open) {
      return;
    }
    place();
    menuRef.current?.querySelector<HTMLButtonElement>("[role=menuitem]")?.focus();
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target as Node;
      if (!menuRef.current?.contains(target) && !buttonRef.current?.contains(target)) {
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
  }, [open, place, close]);

  if (options.length === 0) {
    return null;
  }

  function onMenuKeyDown(event: ReactKeyboardEvent<HTMLDivElement>) {
    const items = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>("[role=menuitem]") ?? []);
    const index = items.indexOf(document.activeElement as HTMLButtonElement);
    switch (event.key) {
      case "Escape":
        event.preventDefault();
        close(true);
        break;
      case "Tab":
        close(false);
        break;
      case "ArrowDown":
        event.preventDefault();
        items[(index + 1) % items.length]?.focus();
        break;
      case "ArrowUp":
        event.preventDefault();
        items[(index - 1 + items.length) % items.length]?.focus();
        break;
      case "Home":
        event.preventDefault();
        items[0]?.focus();
        break;
      case "End":
        event.preventDefault();
        items[items.length - 1]?.focus();
        break;
    }
  }

  return (
    <div className="action-menu">
      <button
        ref={buttonRef}
        type="button"
        className={`btn action-menu__trigger${size === "sm" ? " btn--sm" : ""}`}
        title="More actions"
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
        <span className="sr-only">
          More actions for {namespace}/{name}
        </span>
      </button>
      {open ? (
        <div
          ref={menuRef}
          id={menuId}
          role="menu"
          aria-label={`Actions for ${name}`}
          className="action-menu__list"
          style={menuStyle}
          onKeyDown={onMenuKeyDown}
        >
          {options.map((option) => (
            <button
              key={option.action}
              type="button"
              role="menuitem"
              tabIndex={-1}
              className="action-menu__item"
              onClick={() => {
                close(true);
                setChosen(option);
              }}
            >
              <span className="action-menu__label">{option.label}</span>
              <span className="action-menu__hint">{option.description}</span>
            </button>
          ))}
        </div>
      ) : null}
      {chosen ? (
        <PlanActionDialog
          namespace={namespace}
          name={name}
          planTimezone={planTimezone}
          context={context}
          option={chosen}
          onClose={() => {
            setChosen(null);
            buttonRef.current?.focus();
          }}
          onApplied={(result) => {
            setChosen(null);
            onApplied(result);
          }}
        />
      ) : null}
    </div>
  );
}

type DeadlineChoice = "none" | "preset" | "until";

interface PlanActionDialogProps {
  namespace: string;
  name: string;
  planTimezone: string;
  context: PlanActionContext;
  option: PlanActionOption;
  onClose: () => void;
  onApplied: (result: PlanActionResponse) => void;
}

const CONFIRM_LABEL: Record<PlanAction, string> = {
  suspend: "Suspend",
  resume: "Resume",
  override: "Start override",
  "cancel-override": "End override",
  restart: "Restart",
  retry: "Retry",
  revert: "Revert",
};

function PlanActionDialog({ namespace, name, planTimezone, context, option, onClose, onApplied }: PlanActionDialogProps) {
  const { action } = option;
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const { mode, viewerTimezone } = useTimezonePreference();
  const displayZone = mode === "viewer" || !planTimezone ? viewerTimezone : planTimezone;
  const entryZone = resolveEntryZones(mode, viewerTimezone, planTimezone).validity;
  const [nowMs] = useState(() => Date.now());
  const presets = action === "suspend" ? suspendPresets(context.nextWakeUp, nowMs, context.controls.suspendUntil) : [];
  const revertOutcome =
    action === "revert"
      ? describeRevertPostOutcome(context.controls, (iso) => formatInTimezone(iso, displayZone))
      : null;

  const isSuspend = action === "suspend";
  const takesDeadline = isSuspend || action === "override";
  const [deadlineChoice, setDeadlineChoice] = useState<DeadlineChoice>(isSuspend ? "preset" : "none");
  const [presetIndex, setPresetIndex] = useState(0);
  const [untilWall, setUntilWall] = useState(() =>
    instantToZonedWall(new Date(nowMs + 3600_000).toISOString(), entryZone),
  );
  const [reason, setReason] = useState("");
  const [target, setTarget] = useState<OverridePhaseTarget>(context.phase === "Hibernated" ? "wakeup" : "hibernate");
  const [fresh, setFresh] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<ParsedApiError | null>(null);
  const [draftError, setDraftError] = useState("");

  useEffect(() => {
    const dialog = dialogRef.current;
    if (dialog && !dialog.open) {
      dialog.showModal();
    }
  }, []);

  function deadlineDraft(): DeadlineDraft {
    if (deadlineChoice === "until") {
      return { kind: "until", wall: untilWall, zone: entryZone };
    }
    if (deadlineChoice === "preset") {
      const preset = presets[presetIndex];
      if (preset?.until) {
        return { kind: "instant", iso: preset.until };
      }
      return { kind: "duration", seconds: preset?.seconds ?? 0 };
    }
    return { kind: "none" };
  }

  async function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const built = buildPlanActionRequest(
      action,
      { deadline: takesDeadline ? deadlineDraft() : undefined, reason, target, fresh },
      Date.now(),
    );
    if (!built.ok) {
      setDraftError(built.error);
      return;
    }
    setDraftError("");
    setError(null);
    setSubmitting(true);
    try {
      const { data, error: apiErr, response } = await createBrowserApiClient().POST(
        "/api/v1/plans/{namespace}/{name}/actions/{action}",
        { params: { path: { namespace, name, action } }, body: built.body },
      );
      if (apiErr || !data) {
        setError(parseApiError(apiErr, response.status));
        return;
      }
      // Say what happened in plain words, with deadlines in the console's chosen timezone.
      const zone = mode === "viewer" || !planTimezone ? viewerTimezone : planTimezone;
      onApplied({ ...data, message: describePlanActionResult(data, (iso) => formatInTimezone(iso, zone)) });
    } catch {
      setError({ status: 0, code: "network_error", message: "Unable to reach the Hibernator API. Check your network connection and retry." });
    } finally {
      setSubmitting(false);
    }
  }

  const deadlineLegend = isSuspend ? "Suspend for" : "Override ends";
  const deadlineChoices: { value: DeadlineChoice; label: string }[] = isSuspend
    ? [
        { value: "preset", label: "Quick pick" },
        { value: "until", label: "Until a time" },
      ]
    : [
        { value: "none", label: "When I end it" },
        { value: "until", label: "At a time" },
      ];

  return (
    <dialog
      ref={dialogRef}
      className="action-dialog"
      aria-labelledby={titleId}
      onCancel={(event) => {
        event.preventDefault();
        if (!submitting) {
          onClose();
        }
      }}
    >
      <form className="stack" style={{ gap: "0.9rem" }} onSubmit={(event) => void onSubmit(event)}>
        <div>
          <h2 id={titleId} className="section-title" style={{ margin: 0 }}>
            {option.label}: <span className="mono">{name}</span>
          </h2>
          <p className="field__hint" style={{ margin: "0.25rem 0 0" }}>
            {option.description}
          </p>
        </div>

        {action === "override" ? (
          <fieldset className="segmented">
            <legend className="segmented__legend">Force the plan to</legend>
            <div className="segmented__options">
              {(["hibernate", "wakeup"] as const).map((value) => (
                <label key={value} className="segmented__option">
                  <input
                    type="radio"
                    name="override-target"
                    value={value}
                    checked={target === value}
                    onChange={() => setTarget(value)}
                  />
                  <span>{value === "hibernate" ? "Hibernate" : "Wake up"}</span>
                </label>
              ))}
            </div>
          </fieldset>
        ) : null}

        {takesDeadline ? (
          <div className="stack" style={{ gap: "0.5rem" }}>
            <fieldset className="segmented">
              <legend className="segmented__legend">{deadlineLegend}</legend>
              <div className="segmented__options">
                {deadlineChoices.map((choice) => (
                  <label key={choice.value} className="segmented__option">
                    <input
                      type="radio"
                      name="deadline-choice"
                      value={choice.value}
                      checked={deadlineChoice === choice.value}
                      onChange={() => setDeadlineChoice(choice.value)}
                    />
                    <span>{choice.label}</span>
                  </label>
                ))}
              </div>
            </fieldset>

            {deadlineChoice === "preset" ? (
              <fieldset className="segmented">
                <legend className="sr-only">Duration</legend>
                <div className="segmented__options" style={{ flexWrap: "wrap" }}>
                  {presets.map((preset, index) => (
                    <label key={preset.label} className="segmented__option">
                      <input
                        type="radio"
                        name="deadline-preset"
                        checked={presetIndex === index}
                        onChange={() => setPresetIndex(index)}
                      />
                      <span>{preset.label}</span>
                    </label>
                  ))}
                </div>
              </fieldset>
            ) : null}

            {deadlineChoice === "until" ? (
              <label className="field">
                <span className="field__label">Until ({entryZone})</span>
                <input
                  type="datetime-local"
                  className="input"
                  value={untilWall}
                  onChange={(event) => setUntilWall(event.target.value)}
                  required
                />
              </label>
            ) : null}

            {deadlineChoice === "preset" && presets[presetIndex]?.until ? (
              <span className="field__hint">
                Next wakeup: {formatInTimezone(presets[presetIndex].until!, entryZone)}
              </span>
            ) : null}
          </div>
        ) : null}

        {isSuspend ? (
          <label className="field">
            <span className="field__label">Reason (optional)</span>
            <input
              type="text"
              className="input"
              value={reason}
              maxLength={MAX_SUSPEND_REASON}
              placeholder="Deploying a fix"
              onChange={(event) => setReason(event.target.value)}
            />
          </label>
        ) : null}

        {action === "restart" || action === "override" ? (
          <label className="row" style={{ gap: "0.45rem", fontSize: "var(--text-sm)" }}>
            <input type="checkbox" checked={fresh} onChange={(event) => setFresh(event.target.checked)} />
            <span>
              Fresh cycle: rebuild the snapshot from the current ScheduleExceptions instead of reusing the
              locked one
            </span>
          </label>
        ) : null}

        {revertOutcome?.willSuspend ? (
          <div className="banner banner--warning" role="note" style={{ fontSize: "var(--text-sm)" }}>
            <div className="stack" style={{ gap: "0.4rem" }}>
              <p style={{ margin: 0 }}>{revertOutcome.summary}</p>
              <p style={{ margin: 0 }}>
                <strong>Want to keep the plan active for particular hours instead?</strong>
              </p>
              <ul style={{ margin: 0, paddingLeft: "1.15rem" }}>
                {revertOutcome.options.map((opt) => (
                  <li key={opt}>{opt}</li>
                ))}
              </ul>
            </div>
          </div>
        ) : revertOutcome ? (
          <p className="field__hint" style={{ margin: 0 }}>
            {revertOutcome.summary}
          </p>
        ) : null}

        {draftError ? (
          <p className="field__hint field__hint--error" role="alert" style={{ margin: 0 }}>
            {draftError}
          </p>
        ) : null}
        {error ? (
          <div className="banner banner--error" role="alert">
            <strong>{error.status === 403 ? "Not allowed" : error.status === 409 ? "Not applicable" : "Failed"}: </strong>
            {error.message}
          </div>
        ) : null}

        <div className="actions" style={{ justifyContent: "flex-end" }}>
          <button type="button" className="btn btn--sm" disabled={submitting} onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn btn--primary btn--sm" disabled={submitting}>
            {submitting ? "Sending..." : isSuspend && context.controls.suspended ? "Update suspension" : CONFIRM_LABEL[action]}
          </button>
        </div>
      </form>
    </dialog>
  );
}
