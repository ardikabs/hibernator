package wellknown

const (
	// AnnotationKeyPrefix is the domain prefix shared by every Hibernator annotation key.
	AnnotationKeyPrefix = "hibernator.ardikabs.com/"

	// AnnotationPlan is the annotation for plan name.
	// NOTE: Same key as LabelPlan — intentional. Both carry the plan name on
	// the same object (labels for selectors, annotations for metadata).
	AnnotationPlan = "hibernator.ardikabs.com/plan"

	// AnnotationPurpose records the human reason for creating a
	// ScheduleException (e.g. "Ramadan support"). Free text, set at creation
	// time via the CLI --purpose flag.
	AnnotationPurpose = "hibernator.ardikabs.com/purpose"

	// AnnotationReference records the external source or reference for creating a
	// ScheduleException (e.g. an email subject, Slack thread link, or ticket URL).
	AnnotationReference = "hibernator.ardikabs.com/reference"

	// AnnotationTarget is the annotation for target name.
	AnnotationTarget = "hibernator.ardikabs.com/target"

	// AnnotationSuspendedAtPhase is the annotation for the plan phase at suspension time.
	AnnotationSuspendedAtPhase = "hibernator.ardikabs.com/suspended-at-phase"

	// AnnotationPreviousRestoreState is the annotation key for previous restore state snapshot.
	AnnotationPreviousRestoreState = "hibernator.ardikabs.com/restore-previous-state"

	// AnnotationRestoredPrefix is the prefix for per-target restoration tracking annotations.
	AnnotationRestoredPrefix = "hibernator.ardikabs.com/restored-"

	// AnnotationRestoreModifiedBy records who last edited a restore entry by hand (CLI or Web UI).
	AnnotationRestoreModifiedBy = "hibernator.ardikabs.com/restore-modified-by"

	// AnnotationRestoreModifiedAt records when a restore entry was last edited by hand (RFC3339, UTC).
	AnnotationRestoreModifiedAt = "hibernator.ardikabs.com/restore-modified-at"

	// AnnotationRetryNow is the annotation key used to trigger a manual retry of a failed plan.
	AnnotationRetryNow = "hibernator.ardikabs.com/retry-now"

	// AnnotationRetryAt is an internal annotation set by the error recovery processor to schedule
	// a precise retry requeue. Value is an RFC3339 timestamp. Removed after the retry executes.
	AnnotationRetryAt = "hibernator.ardikabs.com/retry-at"

	// AnnotationSuspendUntil is the annotation key for the deadline when auto-resume should occur.
	// Value format: RFC3339 timestamp (e.g., "2026-01-15T06:00:00Z").
	//
	// The annotation suspends the plan on its own: while the deadline is in the future the plan
	// is suspended even with spec.suspend=false (annotation-only suspension). The controller
	// never writes spec for that form, so it does not drift from a GitOps source of truth.
	// At the deadline the controller removes this annotation and AnnotationSuspendReason, and
	// also clears spec.suspend when the plan was suspended through spec. A value that is not
	// RFC3339 is ignored (logged), never read as an indefinite suspension.
	// See internal/suspension.
	AnnotationSuspendUntil = "hibernator.ardikabs.com/suspend-until"

	// AnnotationSuspendReason is the annotation key for recording the reason for suspension.
	// Removed by the controller when the plan resumes.
	AnnotationSuspendReason = "hibernator.ardikabs.com/suspend-reason"

	// AnnotationRevert is the annotation key used to trigger a revert operation.
	// When set on a plan in PhaseError, the controller will transition the plan
	// to WakingUp to restore successfully hibernated targets and skip failed ones.
	// The annotation is consumed during the revert flow:
	//   - During hibernation window: sets AnnotationSuspendUntil to the next wake-up (annotation-only,
	//     spec untouched) + AnnotationSuspendReason="revert"; falls back to spec.suspend=true when the
	//     schedule has no upcoming wake-up
	//   - During active window: removed after successful revert to Active
	AnnotationRevert = "hibernator.ardikabs.com/revert"

	// AnnotationOverrideAction is the annotation key that enables manual phase override mode.
	// While set to "true", schedule-driven phase transitions are suppressed and the direction
	// specified by AnnotationOverridePhaseTarget is applied instead.
	//
	// The annotation is persistent — the controller never removes it; the user is responsible
	// for deleting it (along with AnnotationOverridePhaseTarget) to restore normal schedule
	// control.
	//
	// Must be accompanied by AnnotationOverridePhaseTarget to specify the direction.
	//
	// Priority: suspension (Spec.Suspend=true or a future AnnotationSuspendUntil) always takes
	// precedence over this annotation.
	AnnotationOverrideAction = "hibernator.ardikabs.com/override-action"

	// AnnotationOverridePhaseTarget is the companion to AnnotationOverrideAction.
	// It specifies which phase the override should target.
	//
	// Valid values: OverridePhaseTargetHibernate, OverridePhaseTargetWakeup.
	AnnotationOverridePhaseTarget = "hibernator.ardikabs.com/override-phase-target"

	// AnnotationOverrideUntil is the annotation key that specifies when the override action
	// will be automatically disabled.
	// Value format: RFC3339 timestamp (e.g., "2026-01-15T06:00:00Z").
	AnnotationOverrideUntil = "hibernator.ardikabs.com/override-until"

	// AnnotationRestart is a one-shot annotation that re-triggers the last executor operation
	// as recorded in .Status.CurrentOperation, even when the plan is already at a stable
	// resting phase (which would normally be a no-op).
	//
	// The controller consumes (deletes) this annotation in a single atomic patch before
	// re-executing the operation, so it is safe to use without causing loops.
	//
	// Works standalone (without AnnotationOverrideAction) or alongside it — when both are
	// present, AnnotationOverrideAction captures the tick and handles restart internally.
	//
	// Value: must be "true" — any other value is treated as absent.
	//
	//   # Re-run wakeup executor while plan is already Active
	//   kubectl annotate hibernateplan <name> hibernator.ardikabs.com/restart=true
	//
	//   # Re-run hibernation executor while plan is already Hibernated
	//   kubectl annotate hibernateplan <name> hibernator.ardikabs.com/restart=true
	AnnotationRestart = "hibernator.ardikabs.com/restart"

	// AnnotationFresh is a companion annotation that can be used with AnnotationRestart
	// or AnnotationOverrideAction to indicate that the operator wants to start a new
	// cycle and rebuild PlanSnapshot from the live ScheduleException state, rather than
	// preserving the locked intent from the previous cycle.
	//
	// Value: must be "true" — any other value is treated as absent.
	//
	//   # Re-run wakeup with a fresh snapshot from the current exception
	//   kubectl annotate hibernateplan <name> hibernator.ardikabs.com/restart=true hibernator.ardikabs.com/fresh=true
	//
	//   # Force wakeup with a fresh snapshot from the current exception
	//   kubectl annotate hibernateplan <name> hibernator.ardikabs.com/override-action=true hibernator.ardikabs.com/override-phase-target=wakeup hibernator.ardikabs.com/fresh=true
	AnnotationFresh = "hibernator.ardikabs.com/fresh"

	// AnnotationConnectorName carries the full connector name of a probe Job.
	AnnotationConnectorName = "hibernator.ardikabs.com/connector-name"

	// AnnotationConnectorNamespace carries the full connector namespace of a probe Job.
	AnnotationConnectorNamespace = "hibernator.ardikabs.com/connector-namespace"

	// AnnotationConnectorGeneration carries the connector generation a probe Job was created for.
	AnnotationConnectorGeneration = "hibernator.ardikabs.com/connector-generation"

	// AnnotationConnectorSecretVersion carries the referenced Secret version a probe Job was created for.
	AnnotationConnectorSecretVersion = "hibernator.ardikabs.com/connector-secret-version"
)

// Override phase target values for AnnotationOverridePhaseTarget.
const (
	// OverridePhaseTargetHibernate targets the Hibernated phase (forces plan to hibernate).
	OverridePhaseTargetHibernate = "hibernate"

	// OverridePhaseTargetWakeup targets the Active phase (forces plan to wake up).
	OverridePhaseTargetWakeup = "wakeup"
)
