// What the delete dialogs say will happen, so the person deleting knows what they are
// giving up before typing the name. Each line matches what the controller actually does on
// delete (internal/provider/processor/plan/state/state_lifecycle.go handleDelete).
import type { Connector, HibernatePlan, ParsedApiError, ScheduleException } from "@/lib/api/types";

/**
 * Non-retriable delete failures (403 Forbidden, 409 Conflict) should close the confirmation
 * modal and surface as a page-level error banner, matching the edit experience.
 */
export function shouldSurfaceDeleteErrorOnPage(error: ParsedApiError): boolean {
  return error.status === 403 || error.status === 409;
}

/** Formats a delete failure for a page-level error notice banner. */
export function formatDeleteErrorNotice(error: ParsedApiError): string {
  return error.status === 409
    ? `409 Conflict: ${error.message}`
    : `Error (${error.status}): ${error.message}`;
}

/** The name must be typed exactly; surrounding spaces from a paste are forgiven. */
export function deleteConfirmationMatches(typed: string, name: string): boolean {
  return typed.trim() === name;
}

const HOLDS_HIBERNATED_TARGETS = new Set(["Hibernating", "Hibernated", "WakingUp", "Error"]);
const RUNS_JOBS = new Set(["Hibernating", "WakingUp"]);

/** What deleting the plan does, most important first. */
export function describePlanDeletion(plan: HibernatePlan): string[] {
  const name = plan.metadata.name;
  const phase = plan.status.phase ?? "";
  const lines = ["Its schedule stops: it won't hibernate or wake anything again."];
  if (HOLDS_HIBERNATED_TARGETS.has(phase)) {
    lines.push(
      "Targets it has hibernated stay hibernated. Deleting the plan doesn't wake them; " +
        "override it to wake up first if you need them back.",
    );
  }
  if (RUNS_JOBS.has(phase)) {
    lines.push("Runner jobs still in progress are stopped part way.");
  }
  lines.push(
    `Its restore data stays in the ConfigMap hibernator-restore-${name}, and its schedule exceptions ` +
      "stay behind but no longer apply.",
  );
  return lines;
}

/** What deleting the exception does to the plan it applies to. */
export function describeExceptionDeletion(exception: ScheduleException): string[] {
  const plan = exception.spec.planRef.name;
  switch (exception.status.state) {
    case "Active":
      return [
        `It's in effect now. ${plan} goes back to its regular schedule, which may hibernate or wake its targets right away.`,
      ];
    case "Expired":
    case "Detached":
      return [`It no longer affects ${plan}; deleting it only removes the record.`];
    default:
      return [`It hasn't started yet, so ${plan} keeps its regular schedule.`];
  }
}

/** What deleting a connector does to the cluster and referenced objects. */
export function describeConnectorDeletion(connector: Connector): string[] {
  const { name, namespace } = connector.metadata;
  if (connector.kind === "CloudProvider") {
    return [
      `Removes CloudProvider ${name} from namespace ${namespace}.`,
      "Any Kubernetes Secret it references stays untouched in the cluster.",
    ];
  }
  return [
    `Removes K8SCluster ${name} from namespace ${namespace}.`,
    "Any kubeconfig Secret or CloudProvider it references stays untouched in the cluster.",
  ];
}
