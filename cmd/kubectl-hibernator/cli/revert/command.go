/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package revert

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/common"
	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/output"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// clockFactory allows unit tests to inject a deterministic clock for schedule evaluation.
var clockFactory = func() clock.Clock { return clock.RealClock{} }

type revertOptions struct {
	root   *common.RootOptions
	dryRun bool
	wait   bool
}

// NewCommand creates the "revert" command.
func NewCommand(opts *common.RootOptions) *cobra.Command {
	revertOpts := &revertOptions{root: opts}

	cmd := &cobra.Command{
		Use:   "revert <plan-name>",
		Short: "Revert an interrupted or failed hibernation by waking up hibernated targets",
		Long: `Selectively wake up targets that were hibernated on a plan in Error, Hibernating, or Suspended (halted mid-hibernation) phase. Targets without live restore data are skipped. See Manual Actions for full details.

Eligible phases:

  - Error: wakes targets that hibernated before the failure; skips failed targets
  - Hibernating: stops remaining stages, lets running shutdown jobs drain, then wakes targets that already hibernated
  - Suspended (with suspended-at-phase=Hibernating): clears suspension and wakes targets that hibernated before suspension

Mid-WakingUp revert is intentionally not supported (to protect restore data integrity and avoid cloud transitional-state errors). To halt a wakeup in progress, either let it finish to Active and run 'kubectl hibernator override <plan> --to hibernate', or run 'kubectl hibernator suspend <plan>' to stop remaining stages.

After wakeup completes:

  - During hibernation window: plan transitions to Suspended until the window
    ends (its next scheduled wakeup), then resumes its schedule
  - During active window: plan transitions to Active

Use --dry-run to preview which targets would be reverted without making changes.`,
		Example: `# Revert a plan stuck in Error phase or mid-hibernation
kubectl hibernator revert my-plan
# Preview which targets would be reverted
kubectl hibernator revert my-plan --dry-run
# Revert and wait for completion
kubectl hibernator revert my-plan --wait`,
		Annotations: map[string]string{"hibernator.ardikabs.com/see-also": "user-guides/override-actions.md"},
		Args:        cobra.ExactArgs(1),
		RunE: output.WrapRunE(func(ctx context.Context, args []string) error {
			return runRevert(ctx, revertOpts, args[0])
		}),
	}

	cmd.Flags().BoolVar(&revertOpts.dryRun, "dry-run", false, "Preview which targets would be reverted without making changes")
	cmd.Flags().BoolVar(&revertOpts.wait, "wait", false, "Wait for the revert operation to complete (polls every 5s, up to 10m)")

	return cmd
}

func runRevert(ctx context.Context, opts *revertOptions, planName string) error {
	c, err := common.ClientFactory(opts.root)
	if err != nil {
		return err
	}

	ns := common.ResolveNamespace(opts.root)
	out := output.FromContext(ctx)

	// Fetch current plan
	var plan hibernatorv1alpha1.HibernatePlan
	if err := c.Get(ctx, types.NamespacedName{Name: planName, Namespace: ns}, &plan); err != nil {
		return fmt.Errorf("failed to get HibernatePlan %q in namespace %q: %w", planName, ns, err)
	}

	// Revert is eligible in Error, Hibernating, or Suspended (halted mid-hibernation).
	if !isRevertEligible(&plan) {
		return revertPhaseError(&plan)
	}

	// Dry-run: preview which targets would be reverted
	if opts.dryRun {
		return runDryRun(ctx, c, out, &plan)
	}

	// Set revert annotation
	patch := client.MergeFrom(plan.DeepCopy())

	if plan.Annotations == nil {
		plan.Annotations = make(map[string]string)
	}
	plan.Annotations[wellknown.AnnotationRevert] = "true"

	if err := c.Patch(ctx, &plan, patch); err != nil {
		return fmt.Errorf("failed to patch HibernatePlan %q: %w", planName, err)
	}

	out.Success("Revert triggered for HibernatePlan %q", planName)
	switch plan.Status.Phase {
	case hibernatorv1alpha1.PhaseHibernating:
		out.Info("Remaining hibernation stages will stop; running jobs will finish draining before targets with live restore data are restored.")
	case hibernatorv1alpha1.PhaseSuspended:
		out.Info("Suspension will be cleared and targets with live restore data will be restored.")
	default:
		out.Info("Targets with live restore data will be restored. Failed targets will be skipped.")
	}

	printPostRevertGuidance(ctx, c, out, &plan)

	// Wait for completion if requested
	if opts.wait {
		return waitForRevert(ctx, c, out, planName, ns)
	}

	return nil
}

// evaluatePostRevertWindow evaluates whether the plan is currently inside an effective
// hibernation window (including active ScheduleExceptions). When true, nextEnd holds the
// scheduled end of the hibernation window (matching idleState's suspend-until deadline).
func evaluatePostRevertWindow(ctx context.Context, c client.Client, plan *hibernatorv1alpha1.HibernatePlan) (inHibernation bool, nextEnd time.Time, ok bool) {
	if len(plan.Spec.Schedule.OffHours) == 0 {
		return false, time.Time{}, false
	}

	var schedExcs []*scheduler.Exception
	var excList hibernatorv1alpha1.ScheduleExceptionList
	if err := c.List(ctx, &excList, client.InNamespace(plan.Namespace)); err == nil {
		for _, exc := range excList.Items {
			if exc.Spec.PlanRef.Name != plan.Name || !exc.DeletionTimestamp.IsZero() {
				continue
			}
			if exc.Status.State == hibernatorv1alpha1.ExceptionStateExpired {
				continue
			}
			schedExcs = append(schedExcs, scheduler.ConvertAPIException(exc))
		}
	}

	res, err := scheduler.NewScheduleEvaluator(clockFactory()).Evaluate(
		scheduler.ConvertAPIWindows(plan.Spec.Schedule.OffHours),
		plan.Spec.Schedule.Timezone,
		schedExcs,
	)
	if err != nil || res == nil {
		return false, time.Time{}, false
	}
	return res.ShouldHibernate, res.NextWakeUpTime, true
}

func formatWindowTime(t time.Time, timezone string) string {
	utc := t.UTC().Format(time.RFC3339)
	if timezone == "" || timezone == "UTC" {
		return utc
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return utc
	}
	return fmt.Sprintf("%s (%s)", t.In(loc).Format("2006-01-02 15:04 MST"), utc)
}

func printPostRevertGuidance(ctx context.Context, c client.Client, out output.Formatter, plan *hibernatorv1alpha1.HibernatePlan) {
	inHibernation, nextEnd, ok := evaluatePostRevertWindow(ctx, c, plan)
	if !ok {
		return
	}

	out.Info("")
	if !inHibernation {
		out.Info("Expected phase after revert: Active (currently outside hibernation window; normal schedule resumes).")
		return
	}

	if !nextEnd.IsZero() {
		out.Info("Expected phase after revert: Suspended until %s (annotation-only; spec.suspend stays untouched).",
			formatWindowTime(nextEnd, plan.Spec.Schedule.Timezone))
	} else {
		out.Info("Expected phase after revert: Suspended (currently inside hibernation window).")
	}
	printSuspendedKeepActiveHint(out, plan.Name, plan.Namespace)
}

func printSuspendedKeepActiveHint(out output.Formatter, planName, namespace string) {
	nsFlag := ""
	if namespace != "" {
		nsFlag = fmt.Sprintf(" -n %s", namespace)
	}
	out.Hint("To keep the plan active for particular hours instead (e.g., hibernate later during this window), either:")
	out.Hint("  1. Adjust suspend-until to when hibernation should resume:")
	out.Hint("       kubectl annotate --overwrite hibernateplan %s%s %s=\"<RFC3339-UTC>\"",
		planName, nsFlag, wellknown.AnnotationSuspendUntil)
	out.Hint("  2. Apply a ScheduleException (type awake) for those hours, then release the Suspended status:")
	out.Hint("       kubectl hibernator exception create keep-awake --plan %s%s --type awake --from \"<start>\" --until \"<end>\" --window-start HH:MM --window-end HH:MM",
		planName, nsFlag)
	out.Hint("       kubectl hibernator resume %s%s", planName, nsFlag)
}

func isRevertEligible(plan *hibernatorv1alpha1.HibernatePlan) bool {
	switch plan.Status.Phase {
	case hibernatorv1alpha1.PhaseError, hibernatorv1alpha1.PhaseHibernating:
		return true
	case hibernatorv1alpha1.PhaseSuspended:
		return plan.Annotations != nil &&
			plan.Annotations[wellknown.AnnotationSuspendedAtPhase] == string(hibernatorv1alpha1.PhaseHibernating)
	default:
		return false
	}
}

func runDryRun(ctx context.Context, c client.Client, out output.Formatter, plan *hibernatorv1alpha1.HibernatePlan) error {
	restoreMgr := restore.NewManager(c, logr.Discard()) // no logger needed for dry-run

	out.Info("Dry-run: Previewing revert for HibernatePlan %q (phase: %s)", plan.Name, plan.Status.Phase)
	switch plan.Status.Phase {
	case hibernatorv1alpha1.PhaseHibernating:
		out.Info("Note: Running shutdown jobs will finish draining before rollback begins; pending targets will not start.")
	case hibernatorv1alpha1.PhaseSuspended:
		out.Info("Note: Suspension markers will be cleared before rollback begins.")
	}
	out.Info("")

	execByTarget := make(map[string]hibernatorv1alpha1.ExecutionStatus, len(plan.Status.Executions))
	for _, e := range plan.Status.Executions {
		execByTarget[e.Target] = e
	}

	out.Info("%-20s %-15s %s", "TARGET", "STATUS", "ACTION")
	out.Info("%-20s %-15s %s", "------", "------", "------")

	revertCount := 0
	drainingCount := 0
	skipCount := 0

	for _, target := range plan.Spec.Targets {
		if plan.Status.Phase == hibernatorv1alpha1.PhaseHibernating {
			if exec, ok := execByTarget[target.Name]; ok && exec.LogsRef != "" && exec.FinishedAt == nil {
				out.Info("%-20s %-15s %s", target.Name, "RUNNING", "Will drain first, then revert if restore data captured")
				drainingCount++
				continue
			}
		}

		data, err := restoreMgr.Load(ctx, plan.Namespace, plan.Name, target.Name)
		if err != nil {
			out.Info("%-20s %-15s %s", target.Name, "ERROR", fmt.Sprintf("Failed to check: %v", err))
			skipCount++
			continue
		}

		if data != nil && data.IsLive {
			out.Info("%-20s %-15s %s", target.Name, "LIVE", "Will be reverted")
			revertCount++
		} else {
			out.Info("%-20s %-15s %s", target.Name, "NO DATA", "Will be skipped (no-op)")
			skipCount++
		}
	}

	out.Info("")
	if drainingCount > 0 {
		out.Info("Summary: %d target(s) will be reverted, %d target(s) draining, %d target(s) will be skipped", revertCount, drainingCount, skipCount)
	} else {
		out.Info("Summary: %d target(s) will be reverted, %d target(s) will be skipped", revertCount, skipCount)
	}

	if revertCount == 0 && drainingCount == 0 {
		if plan.Status.Phase == hibernatorv1alpha1.PhaseError {
			out.Warning("No targets have live restore data. Revert would be a no-op.")
		} else {
			out.Info("No targets have live restore data. Plan will transition cleanly without running wakeup jobs.")
		}
	}

	printPostRevertGuidance(ctx, c, out, plan)

	return nil
}

func waitForRevert(ctx context.Context, c client.Client, out output.Formatter, planName, ns string) error {
	out.Info("Waiting for revert to complete...")

	pollInterval := 5 * time.Second
	maxWait := 10 * time.Minute
	deadline := time.Now().Add(maxWait)

	for time.Now().Before(deadline) {
		var plan hibernatorv1alpha1.HibernatePlan
		if err := c.Get(ctx, types.NamespacedName{Name: planName, Namespace: ns}, &plan); err != nil {
			return fmt.Errorf("failed to poll plan status: %w", err)
		}

		revertPending := plan.Annotations[wellknown.AnnotationRevert] == "true"

		switch plan.Status.Phase {
		case hibernatorv1alpha1.PhaseActive:
			if !revertPending {
				out.Success("Revert completed. Plan is now Active.")
				return nil
			}
		case hibernatorv1alpha1.PhaseSuspended:
			// When revert starts from PhaseSuspended, the plan stays Suspended until the
			// controller picks up the revert annotation. Only treat Suspended as terminal
			// once the revert annotation has been consumed.
			if !revertPending {
				if until := plan.Annotations[wellknown.AnnotationSuspendUntil]; until != "" {
					if parsed, err := time.Parse(time.RFC3339, until); err == nil {
						out.Success("Revert completed. Plan is now Suspended until %s (revert during hibernation window).",
							formatWindowTime(parsed, plan.Spec.Schedule.Timezone))
					} else {
						out.Success("Revert completed. Plan is now Suspended until %s (revert during hibernation window).", until)
					}
				} else {
					out.Success("Revert completed. Plan is now Suspended (revert during hibernation window).")
				}
				printSuspendedKeepActiveHint(out, planName, ns)
				return nil
			}
		case hibernatorv1alpha1.PhaseError:
			// Still in Error - check if revert annotation is gone (meaning revert failed or no-op)
			if !revertPending {
				out.Warning("Revert annotation was removed but plan is still in Error phase.")
				out.Info("This may indicate no targets had live restore data, a drain timeout, or a wakeup failure.")
				return nil
			}
			// Revert annotation still present - revert is in progress
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
			// Continue polling
		}
	}

	return fmt.Errorf("timeout waiting for revert to complete (waited %s)", maxWait)
}

func revertPhaseError(plan *hibernatorv1alpha1.HibernatePlan) error {
	planName := plan.Name
	phase := plan.Status.Phase

	if phase == hibernatorv1alpha1.PhaseWakingUp {
		return fmt.Errorf(`HibernatePlan %q is in "WakingUp" phase — mid-wakeup revert is not supported

Reverting an in-progress wakeup is intentionally unsupported to protect restore data integrity and avoid cloud transitional-state errors.

Recommended alternatives:
  1. Wait for WakingUp to reach Active, then run:
       kubectl hibernator override %s --to hibernate --until "<deadline>"
  2. To halt remaining wakeup stages immediately:
       kubectl hibernator suspend %s --until "<deadline>" --reason "halt wakeup"`, planName, planName, planName)
	}

	if phase == hibernatorv1alpha1.PhaseSuspended {
		suspendedAt := plan.Annotations[wellknown.AnnotationSuspendedAtPhase]
		if suspendedAt == "" {
			suspendedAt = "unknown"
		}
		return fmt.Errorf(`HibernatePlan %q is in "Suspended" phase (suspended at %q), not suspended mid-hibernation — cannot revert

Revert is available for plans in Error, Hibernating, or Suspended (halted at Hibernating) phase.

To check the plan status and available actions:
  kubectl hibernator describe %s`, planName, suspendedAt, planName)
	}

	inPhase := fmt.Sprintf("is in %q phase", phase)
	if phase == "" {
		inPhase = "has no recorded phase yet (the controller has not reconciled it)"
	}
	return fmt.Errorf(`HibernatePlan %q %s — cannot revert

Revert is available for plans in Error, Hibernating, or Suspended (halted at Hibernating) phase.
It selectively wakes up targets that captured live restore data and skips targets without live data.

To check the plan status and available actions:
  kubectl hibernator describe %s`, planName, inPhase, planName)
}
