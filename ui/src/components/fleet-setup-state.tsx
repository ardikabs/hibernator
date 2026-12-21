import { AppLink } from "@/components/app-link";

export type FleetSetupStep = "connector" | "plan" | "unknown";

// FleetSetupState is the status board's empty state: it walks a new install through
// connector first, then plan. "unknown" covers a caller who cannot list connectors.
export function FleetSetupState({ step }: { step: FleetSetupStep }) {
  if (step === "connector") {
    return (
      <div className="state-box" data-setup-step="connector">
        <p className="state-box__title">Create a connector first: every executor except noop needs one</p>
        <p className="state-box__message">
          A connector tells Hibernator how to reach an AWS account or a Kubernetes cluster. Once one is set up
          and not failing its probe, create a plan that uses it.
        </p>
        <div className="actions" style={{ justifyContent: "center" }}>
          <AppLink href="/connectors/new" className="btn btn--primary">
            New connector
          </AppLink>
        </div>
      </div>
    );
  }

  if (step === "plan") {
    return (
      <div className="state-box" data-setup-step="plan">
        <p className="state-box__title">Create a plan</p>
        <p className="state-box__message">
          A connector is set up. Create a HibernatePlan to schedule off-hours for its resources; the controller
          probes a connector once a plan uses it. Plans that only use the noop executor need no connector.
        </p>
        <div className="actions" style={{ justifyContent: "center" }}>
          <AppLink href="/plans/new" className="btn btn--primary">
            Create HibernatePlan
          </AppLink>
        </div>
      </div>
    );
  }

  return (
    <div className="state-box" data-setup-step="unknown">
      <p className="state-box__title">No HibernatePlans found</p>
      <p className="state-box__message">
        No HibernatePlans are visible to your account. Create a plan, or check that a ready{" "}
        <AppLink href="/connectors">connector</AppLink> exists and that you can read the plan&apos;s namespace.
      </p>
      <div className="actions" style={{ justifyContent: "center" }}>
        <AppLink href="/plans/new" className="btn btn--primary">
          Create HibernatePlan
        </AppLink>
      </div>
    </div>
  );
}
