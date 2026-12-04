"use client";

import type {
  ExecutionCycle,
  ExecutionOperationSummary,
  ExecutionStatus,
  HibernatePlan,
  Target,
} from "@/lib/api/types";
import { StatusBadge } from "./status-badge";
import { TimezoneTimestamp } from "./timezone-timestamp";

export interface ExecutionStageNode {
  target: Target;
  execution?: ExecutionStatus;
  dependencies: string[];
}

export interface ExecutionStageView {
  index: number;
  name: string;
  parallel: boolean;
  maxConcurrency?: number;
  nodes: ExecutionStageNode[];
}

function findExecutionForTarget(
  target: Target,
  executions: ExecutionStatus[],
): ExecutionStatus | undefined {
  const composite = `${target.type}/${target.name}`;
  return executions.find((exec) => exec.target === target.name || exec.target === composite);
}

function resolveTarget(
  targetName: string,
  targetByName: Map<string, Target>,
  executions: ExecutionStatus[],
): Target {
  const existing = targetByName.get(targetName);
  if (existing) {
    return existing;
  }
  const exec = executions.find(
    (item) => item.target === targetName || item.target.endsWith(`/${targetName}`),
  );
  return {
    name: targetName,
    type: exec?.executor ?? "unknown",
    connectorRef: {
      kind: "CloudProvider",
      name: "unspecified",
    },
  };
}

export function buildExecutionStages(plan: HibernatePlan): ExecutionStageView[] {
  const targets = plan.spec.targets ?? [];
  const executions = plan.status.executions ?? [];
  const strategy = plan.spec.execution.strategy;

  const targetByName = new Map<string, Target>();
  for (const target of targets) {
    targetByName.set(target.name, target);
  }

  const makeNode = (targetName: string, dependencies: string[] = []): ExecutionStageNode => {
    const target = resolveTarget(targetName, targetByName, executions);
    return {
      target,
      execution: findExecutionForTarget(target, executions),
      dependencies,
    };
  };

  if (strategy.type === "Staged") {
    const stages = strategy.stages ?? [];
    const assigned = new Set<string>();
    const result: ExecutionStageView[] = stages.map((stage, index) => {
      const nodes = stage.targets.map((name) => {
        assigned.add(name);
        return makeNode(name);
      });
      return {
        index,
        name: stage.name || `Stage ${index + 1}`,
        parallel: Boolean(stage.parallel),
        maxConcurrency: stage.maxConcurrency ?? strategy.maxConcurrency,
        nodes,
      };
    });

    const unassigned = targets.filter((t) => !assigned.has(t.name));
    if (unassigned.length > 0) {
      result.push({
        index: result.length,
        name: "Unassigned Targets",
        parallel: false,
        maxConcurrency: strategy.maxConcurrency,
        nodes: unassigned.map((t) => makeNode(t.name)),
      });
    }
    return result;
  }

  if (strategy.type === "DAG") {
    const dependencies = strategy.dependencies ?? [];
    const orderedNames: string[] = [];
    const seen = new Set<string>();
    for (const target of targets) {
      if (!seen.has(target.name)) {
        seen.add(target.name);
        orderedNames.push(target.name);
      }
    }
    for (const dep of dependencies) {
      for (const name of [dep.from, dep.to]) {
        if (name && !seen.has(name)) {
          seen.add(name);
          orderedNames.push(name);
        }
      }
    }

    const inDegree = new Map<string, number>();
    const outgoing = new Map<string, string[]>();
    const incoming = new Map<string, string[]>();

    for (const name of orderedNames) {
      inDegree.set(name, 0);
      outgoing.set(name, []);
      incoming.set(name, []);
    }

    for (const dep of dependencies) {
      if (!dep.from || !dep.to || dep.from === dep.to) {
        continue;
      }
      const outs = outgoing.get(dep.from);
      const ins = incoming.get(dep.to);
      if (outs && ins && !outs.includes(dep.to)) {
        outs.push(dep.to);
        ins.push(dep.from);
        inDegree.set(dep.to, (inDegree.get(dep.to) ?? 0) + 1);
      }
    }

    const stages: ExecutionStageView[] = [];
    const remaining = new Set<string>(orderedNames);
    let levelIndex = 0;

    while (remaining.size > 0) {
      const ready = orderedNames.filter(
        (name) => remaining.has(name) && (inDegree.get(name) ?? 0) === 0,
      );

      if (ready.length === 0) {
        // Guard against cyclic dependency graphs so UI always renders cleanly.
        const cyclic = orderedNames.filter((name) => remaining.has(name));
        stages.push({
          index: levelIndex,
          name: `Level ${levelIndex + 1} (Unresolved Cycle)`,
          parallel: cyclic.length > 1,
          maxConcurrency: strategy.maxConcurrency,
          nodes: cyclic.map((name) => makeNode(name, incoming.get(name) ?? [])),
        });
        break;
      }

      for (const name of ready) {
        remaining.delete(name);
      }
      for (const name of ready) {
        for (const neighbor of outgoing.get(name) ?? []) {
          inDegree.set(neighbor, Math.max(0, (inDegree.get(neighbor) ?? 0) - 1));
        }
      }

      stages.push({
        index: levelIndex,
        name: `Level ${levelIndex + 1}`,
        parallel: ready.length > 1,
        maxConcurrency: strategy.maxConcurrency,
        nodes: ready.map((name) => makeNode(name, incoming.get(name) ?? [])),
      });
      levelIndex += 1;
    }

    return stages;
  }

  if (strategy.type === "Sequential") {
    return targets.map((target, index) => ({
      index,
      name: `Step ${index + 1}`,
      parallel: false,
      nodes: [makeNode(target.name)],
    }));
  }

  // Parallel strategy: all targets execute together in a single parallel stage.
  return [
    {
      index: 0,
      name: "Parallel Stage",
      parallel: true,
      maxConcurrency: strategy.maxConcurrency,
      nodes: targets.map((target) => makeNode(target.name)),
    },
  ];
}

export function formatExecutionDuration(startedAt?: string, finishedAt?: string): string | null {
  if (!startedAt) {
    return null;
  }
  const startMs = Date.parse(startedAt);
  if (Number.isNaN(startMs)) {
    return null;
  }
  if (!finishedAt) {
    return "In progress";
  }
  const endMs = Date.parse(finishedAt);
  if (Number.isNaN(endMs) || endMs < startMs) {
    return null;
  }
  const totalSeconds = Math.floor((endMs - startMs) / 1000);
  if (totalSeconds < 60) {
    return `${totalSeconds}s`;
  }
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  if (hours > 0) {
    return `${hours}h ${minutes}m ${seconds}s`;
  }
  return `${minutes}m ${seconds}s`;
}

// Matches wellknown.ExecutionIDLogPrefix, the scheme the controller prepends to logsRef.
const EXECUTION_ID_LOG_PREFIX = "execution-id://";

// Returns the bare execution ID used as the runner's log channel key. jobRef is deliberately
// not a fallback: the Job name (runner-<plan>-<target>-<rand>) never matches the execution ID.
export function resolveExecutionLogId(exec?: ExecutionStatus): string | undefined {
  if (!exec) {
    return undefined;
  }
  const fromApi = exec.executionId?.trim();
  if (fromApi) {
    return fromApi;
  }
  const logsRef = exec.logsRef?.trim();
  if (!logsRef) {
    return undefined;
  }
  const stripped = logsRef.startsWith(EXECUTION_ID_LOG_PREFIX)
    ? logsRef.slice(EXECUTION_ID_LOG_PREFIX.length)
    : logsRef;
  return stripped || undefined;
}

// Phases in which runner Jobs of the current cycle can still be producing logs.
// Error is included: in Strict mode the controller moves the plan to Error
// (upstream-failed DAG target, FailFast job-create failure) without deleting
// sibling Jobs, which keep running and streaming.
const LIVE_LOG_PHASES: ReadonlySet<string> = new Set(["Hibernating", "WakingUp", "Error"]);

/**
 * Reports whether the execution's runner logs can still be tailed. The log
 * stream is live pub/sub only in P1: nothing is replayed, so an execution is
 * eligible only while it is Pending or Running, not yet finished, in
 * status.executions (the current cycle), and the plan phase still allows
 * in-flight runners. Once the plan settles (Hibernated, Active, ...) a leftover
 * Running entry is stale. Recorded history is always finished, because the
 * controller writes a cycle's summary once the operation ends.
 */
export function canLiveTailExecution(plan: HibernatePlan, executionId?: string): boolean {
  if (!executionId) {
    return false;
  }
  if (!LIVE_LOG_PHASES.has(plan.status.phase ?? "")) {
    return false;
  }
  return (plan.status.executions ?? []).some(
    (exec) =>
      (exec.state === "Pending" || exec.state === "Running") &&
      !exec.finishedAt &&
      resolveExecutionLogId(exec) === executionId,
  );
}

function LiveOnlyExecutionId({ executionId }: { executionId: string }) {
  return (
    <div className="field__hint" data-live-logs-unavailable="true">
      Execution <span className="mono">{executionId}</span>. Runner logs stream live only while the
      target runs and are not kept afterwards.
    </div>
  );
}

export interface PlanDagViewProps {
  plan: HibernatePlan;
  selectedExecutionId?: string;
  onSelectExecution?: (executionId: string, targetName?: string) => void;
  /** Stop following the selected execution's logs; the "Viewing Live Logs" button calls it. */
  onStopViewing?: () => void;
}

function OperationSummaryBlock({
  label,
  summary,
  planTimezone,
  selectedExecutionId,
  onSelectExecution,
  canLiveTail,
}: {
  label: string;
  summary?: ExecutionOperationSummary;
  planTimezone: string;
  selectedExecutionId?: string;
  onSelectExecution?: (executionId: string, targetName?: string) => void;
  canLiveTail: (executionId?: string) => boolean;
}) {
  if (!summary) {
    return (
      <div className="muted" style={{ fontSize: "0.82rem" }}>
        {label}: Not executed in this cycle
      </div>
    );
  }

  const duration = formatExecutionDuration(summary.startTime, summary.endTime);
  const results = summary.targetResults ?? [];

  return (
    <div className="stack" style={{ gap: "0.5rem" }}>
      <div className="row" style={{ justifyContent: "space-between" }}>
        <div className="row">
          <strong>{label}</strong>
          <StatusBadge
            status={summary.success ? "Completed" : "Failed"}
            label={summary.success ? "Succeeded" : "Failed"}
            compact
          />
          {duration ? <span className="tag tabular-nums">{duration}</span> : null}
        </div>
        <div className="row" style={{ fontSize: "0.8rem" }}>
          <TimezoneTimestamp iso={summary.startTime} planTimezone={planTimezone} inline />
          {summary.endTime ? (
            <>
              <span className="muted">to</span>
              <TimezoneTimestamp iso={summary.endTime} planTimezone={planTimezone} inline />
            </>
          ) : null}
        </div>
      </div>

      {summary.errorMessage ? (
        <div className="banner banner--error banner--compact">
          {summary.errorMessage}
        </div>
      ) : null}

      {results.length > 0 ? (
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Execution</th>
                <th>State</th>
                <th>Attempts</th>
                <th>Duration</th>
                <th>Message</th>
              </tr>
            </thead>
            <tbody>
              {results.map((res) => {
                const resDuration = formatExecutionDuration(res.startedAt, res.finishedAt);
                const isSelected = Boolean(res.executionId && selectedExecutionId === res.executionId);
                const canTail = Boolean(res.executionId && onSelectExecution && canLiveTail(res.executionId));
                return (
                  <tr
                    key={`${label}:${res.target}:${res.executionId ?? "none"}`}
                    aria-current={isSelected ? "true" : undefined}
                  >
                    <td>
                      {/* The execution's name links to it, as plan names link to plans: here that
                          is its live runner logs, below on this page. */}
                      <div className="stack" style={{ gap: "0.15rem" }}>
                        {canTail ? (
                          <a
                            href="#live-logs"
                            className="mono"
                            style={{ fontWeight: 600 }}
                            data-execution-link={res.executionId}
                            onClick={() => onSelectExecution!(res.executionId!, res.target)}
                          >
                            {res.target}
                          </a>
                        ) : (
                          <span className="mono">{res.target}</span>
                        )}
                        {res.executionId ? (
                          <span
                            className="mono muted"
                            style={{ fontSize: "0.74rem" }}
                            data-live-logs-unavailable={canTail ? undefined : "true"}
                            title={canTail ? undefined : "Runner logs stream live only while the target runs and are not kept afterwards."}
                          >
                            {res.executionId}
                            {isSelected ? " (viewing logs)" : ""}
                          </span>
                        ) : null}
                      </div>
                    </td>
                    <td>
                      <StatusBadge status={res.state} compact />
                    </td>
                    <td className="tabular-nums">{res.attempts}</td>
                    <td className="tabular-nums">{resDuration ?? "Not recorded"}</td>
                    <td>{res.message || <span className="muted">None</span>}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      ) : null}
    </div>
  );
}

export function PlanDagView({
  plan,
  selectedExecutionId,
  onSelectExecution,
  onStopViewing,
}: PlanDagViewProps) {
  const stages = buildExecutionStages(plan);
  const strategy = plan.spec.execution.strategy;
  const recentCycles: ExecutionCycle[] = (plan.status.executionHistory ?? []).slice(-5).reverse();
  const planTimezone = plan.spec.schedule.timezone;
  const canLiveTail = (executionId?: string) => canLiveTailExecution(plan, executionId);

  return (
    <div className="stack">
      <section className="panel" aria-labelledby="execution-stages-heading">
        <div className="panel__header">
          <div>
            <h2 id="execution-stages-heading" className="section-title" style={{ marginBottom: "0.2rem" }}>
              Execution Plan ({strategy.type})
            </h2>
            <p className="page-subtitle" style={{ marginTop: 0 }}>
              {plan.spec.targets.length} target{plan.spec.targets.length === 1 ? "" : "s"} across{" "}
              {stages.length} stage{stages.length === 1 ? "" : "s"}
              {strategy.maxConcurrency ? `, max concurrency ${strategy.maxConcurrency}` : ""}
            </p>
          </div>
          <div className="row">
            {plan.status.currentOperation ? (
              <span className="tag">Operation: {plan.status.currentOperation}</span>
            ) : null}
            {plan.status.operationTrigger ? (
              <span className="tag">Trigger: {plan.status.operationTrigger}</span>
            ) : null}
            {plan.status.currentCycleID ? (
              <span className="tag mono">Cycle: {plan.status.currentCycleID}</span>
            ) : null}
          </div>
        </div>

        {stages.length === 0 || plan.spec.targets.length === 0 ? (
          <div className="state-box">
            <h3 className="state-box__title">No targets configured</h3>
            <p className="state-box__message">
              Add at least one target to define execution stages for this plan.
            </p>
          </div>
        ) : (
          <div className="dag-stages">
            {stages.map((stage) => (
              <div key={`${stage.index}:${stage.name}`} className="dag-stage">
                <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.5rem" }}>
                  <h3 className="dag-stage__title" style={{ margin: 0 }}>
                    {stage.name}
                  </h3>
                  <div className="row" style={{ gap: "0.3rem" }}>
                    <span className="tag">{stage.parallel ? "Parallel" : "Sequential"}</span>
                    {stage.maxConcurrency ? (
                      <span className="tag tabular-nums">Max {stage.maxConcurrency}</span>
                    ) : null}
                  </div>
                </div>

                {stage.nodes.map(({ target, execution, dependencies }) => {
                  const state = execution?.state ?? "Pending";
                  const executor = execution?.executor || target.type;
                  const duration = formatExecutionDuration(
                    execution?.startedAt,
                    execution?.finishedAt,
                  );
                  const logId = resolveExecutionLogId(execution);
                  const canTail = Boolean(logId && onSelectExecution && canLiveTail(logId));
                  const isSelected = Boolean(logId && selectedExecutionId === logId);

                  return (
                    <article key={target.name} className="dag-node">
                      <div className="row" style={{ justifyContent: "space-between", marginBottom: "0.35rem" }}>
                        <strong className="mono">{target.name}</strong>
                        <StatusBadge status={state} compact />
                      </div>

                      <div className="row" style={{ gap: "0.35rem", marginBottom: "0.4rem" }}>
                        <span className="tag">{executor}</span>
                        <span className="tag">
                          {target.connectorRef.kind}: {target.connectorRef.name}
                        </span>
                        {execution?.attempts ? (
                          <span className="tag tabular-nums">
                            Attempts: {execution.attempts}
                          </span>
                        ) : null}
                        {duration ? <span className="tag tabular-nums">{duration}</span> : null}
                      </div>

                      {dependencies.length > 0 ? (
                        <div className="field__hint" style={{ marginBottom: "0.35rem" }}>
                          Depends on: <span className="mono">{dependencies.join(", ")}</span>
                        </div>
                      ) : null}

                      {execution?.startedAt ? (
                        <div style={{ fontSize: "0.78rem", marginBottom: "0.35rem" }}>
                          <span className="muted">Started: </span>
                          <TimezoneTimestamp
                            iso={execution.startedAt}
                            planTimezone={planTimezone}
                            inline
                          />
                        </div>
                      ) : null}

                      {execution?.message ? (
                        <p
                          style={{
                            margin: "0 0 0.4rem",
                            fontSize: "0.82rem",
                            color: "var(--text-secondary)",
                          }}
                        >
                          {execution.message}
                        </p>
                      ) : null}

                      {execution?.jobRef || execution?.restoreConfigMapRef || execution?.restoreRef ? (
                        <div
                          className="stack"
                          style={{ gap: "0.2rem", fontSize: "0.76rem", marginBottom: "0.45rem" }}
                        >
                          {execution.jobRef ? (
                            <div>
                              <span className="muted">Job: </span>
                              <span className="mono">{execution.jobRef}</span>
                            </div>
                          ) : null}
                          {execution.restoreConfigMapRef ? (
                            <div>
                              <span className="muted">Restore ConfigMap: </span>
                              <span className="mono">{execution.restoreConfigMapRef}</span>
                            </div>
                          ) : null}
                          {execution.restoreRef ? (
                            <div>
                              <span className="muted">Restore Ref: </span>
                              <span className="mono">{execution.restoreRef}</span>
                            </div>
                          ) : null}
                        </div>
                      ) : null}

                      {canTail && logId ? (
                        <button
                          type="button"
                          className={`btn btn--sm${isSelected ? " btn--active" : ""}`}
                          aria-pressed={isSelected}
                          title={isSelected ? "Click to stop viewing these logs" : undefined}
                          onClick={() =>
                            isSelected && onStopViewing ? onStopViewing() : onSelectExecution!(logId, target.name)
                          }
                        >
                          {isSelected ? "Viewing Live Logs" : "Tail Runner Logs"}
                        </button>
                      ) : logId ? (
                        <LiveOnlyExecutionId executionId={logId} />
                      ) : null}
                    </article>
                  );
                })}
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="panel" aria-labelledby="execution-history-heading">
        <div className="panel__header">
          <div>
            <h2 id="execution-history-heading" className="section-title" style={{ marginBottom: "0.2rem" }}>
              Recent Execution History
            </h2>
            <p className="page-subtitle" style={{ marginTop: 0 }}>
              Last 5 recorded hibernation and wakeup cycles
            </p>
          </div>
        </div>

        {recentCycles.length === 0 ? (
          <div className="state-box">
            <h3 className="state-box__title">No execution cycles recorded yet</h3>
            <p className="state-box__message">
              Completed shutdown and wakeup cycles will appear here with per-target results.
            </p>
          </div>
        ) : (
          <div className="stack">
            {recentCycles.map((cycle) => (
              <div
                key={cycle.cycleId}
                style={{
                  border: "1px solid var(--border-subtle)",
                  borderRadius: "var(--radius-sm)",
                  padding: "0.85rem",
                }}
              >
                <div className="row" style={{ marginBottom: "0.65rem" }}>
                  <span className="tag mono">Cycle {cycle.cycleId}</span>
                </div>
                <div className="stack" style={{ gap: "0.85rem" }}>
                  <OperationSummaryBlock
                    label="Shutdown"
                    summary={cycle.shutdownExecution}
                    planTimezone={planTimezone}
                    selectedExecutionId={selectedExecutionId}
                    onSelectExecution={onSelectExecution}
                    canLiveTail={canLiveTail}
                  />
                  <OperationSummaryBlock
                    label="WakeUp"
                    summary={cycle.wakeupExecution}
                    planTimezone={planTimezone}
                    selectedExecutionId={selectedExecutionId}
                    onSelectExecution={onSelectExecution}
                    canLiveTail={canLiveTail}
                  />
                </div>
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}
