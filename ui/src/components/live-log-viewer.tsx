"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import type { ExecutionStreamEvent } from "@/lib/api/types";

type LogLevelFilter = "all" | "info" | "warn" | "error";
type ConnectionState = "idle" | "connecting" | "connected" | "completed" | "error";

interface LogEntry {
  id: string;
  timestamp: string;
  level: string;
  message: string;
  fields?: Record<string, string>;
}

export interface LiveLogViewerProps {
  namespace: string;
  planName: string;
  executionId?: string;
  targetName?: string;
}

function normalizeLevel(raw?: string): "info" | "warn" | "error" {
  const value = (raw ?? "info").toLowerCase();
  if (value === "error" || value === "err" || value === "fatal") {
    return "error";
  }
  if (value === "warn" || value === "warning") {
    return "warn";
  }
  return "info";
}

// EventSource.CLOSED per the HTML spec; EventSource is not defined during SSR.
const EVENT_SOURCE_CLOSED = 2;

// describeStreamError distinguishes a transient drop, which the browser retries
// on its own, from a CLOSED stream (non-200 response such as 401/403/404, or a
// non-event-stream body), which the browser never retries.
export function describeStreamError(readyState: number): string {
  if (readyState === EVENT_SOURCE_CLOSED) {
    return "Log stream closed and will not reconnect. The execution may no longer be available or your session may have expired. Reload the page to retry.";
  }
  return "Log stream disconnected or unavailable. Waiting to reconnect.";
}

function formatLogTime(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) {
    return iso;
  }
  return date.toISOString().slice(11, 23);
}

export function LiveLogViewer({
  namespace,
  planName,
  executionId,
  targetName,
}: LiveLogViewerProps) {
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [levelFilter, setLevelFilter] = useState<LogLevelFilter>("all");
  const [autoScroll, setAutoScroll] = useState<boolean>(true);
  const [connectionState, setConnectionState] = useState<ConnectionState>("idle");
  const [statusMessage, setStatusMessage] = useState<string>("");
  const [progress, setProgress] = useState<{ phase?: string; percent?: number; message?: string } | null>(null);
  const [completion, setCompletion] = useState<{ success: boolean; error?: string; timestamp: string } | null>(null);

  const containerRef = useRef<HTMLDivElement | null>(null);
  const sequenceRef = useRef<number>(0);

  useEffect(() => {
    setLogs([]);
    setProgress(null);
    setCompletion(null);
    setStatusMessage("");

    if (!executionId) {
      setConnectionState("idle");
      return;
    }

    if (typeof EventSource === "undefined") {
      setConnectionState("error");
      setStatusMessage("Live log streaming is not supported in this browser environment.");
      return;
    }

    const url = `/api/v1/stream/logs/${encodeURIComponent(namespace)}/${encodeURIComponent(planName)}/${encodeURIComponent(executionId)}`;
    setConnectionState("connecting");

    const source = new EventSource(url, { withCredentials: true });
    let completed = false;

    const handlePayload = (rawData: string) => {
      let event: ExecutionStreamEvent;
      try {
        event = JSON.parse(rawData) as ExecutionStreamEvent;
      } catch {
        return;
      }

      if (event.type === "heartbeat") {
        setConnectionState((prev) => (prev === "completed" ? prev : "connected"));
        return;
      }

      if (event.type === "log") {
        setConnectionState((prev) => (prev === "completed" ? prev : "connected"));
        sequenceRef.current += 1;
        const entry: LogEntry = {
          id: `${event.timestamp}-${sequenceRef.current}`,
          timestamp: event.timestamp,
          level: event.level || "info",
          message: event.message || "",
          fields: event.fields,
        };
        setLogs((prev) => {
          const next = [...prev, entry];
          return next.length > 1000 ? next.slice(next.length - 1000) : next;
        });
        return;
      }

      if (event.type === "progress") {
        setConnectionState((prev) => (prev === "completed" ? prev : "connected"));
        setProgress({
          phase: event.phase,
          percent: event.progressPercent,
          message: event.message,
        });
        return;
      }

      if (event.type === "completion") {
        completed = true;
        setConnectionState("completed");
        setCompletion({
          success: Boolean(event.success),
          error: event.error,
          timestamp: event.timestamp,
        });
        if (event.success) {
          setProgress((prev) => ({
            phase: prev?.phase ?? "Completed",
            percent: 100,
            message: event.message ?? prev?.message,
          }));
        }
        source.close();
      }
    };

    const onEvent = (ev: Event) => {
      const msg = ev as MessageEvent<string>;
      if (typeof msg.data === "string") {
        handlePayload(msg.data);
      }
    };

    source.onopen = () => {
      if (!completed) {
        setConnectionState("connected");
        setStatusMessage("");
      }
    };

    source.onerror = () => {
      if (completed) {
        return;
      }
      setConnectionState("error");
      setStatusMessage(describeStreamError(source.readyState));
    };

    source.addEventListener("log", onEvent);
    source.addEventListener("progress", onEvent);
    source.addEventListener("completion", onEvent);
    source.addEventListener("heartbeat", onEvent);
    source.onmessage = onEvent;

    return () => {
      source.removeEventListener("log", onEvent);
      source.removeEventListener("progress", onEvent);
      source.removeEventListener("completion", onEvent);
      source.removeEventListener("heartbeat", onEvent);
      source.close();
    };
  }, [namespace, planName, executionId]);

  const filteredLogs = useMemo(() => {
    if (levelFilter === "all") {
      return logs;
    }
    return logs.filter((entry) => normalizeLevel(entry.level) === levelFilter);
  }, [logs, levelFilter]);

  useEffect(() => {
    if (!autoScroll || !containerRef.current) {
      return;
    }
    containerRef.current.scrollTop = containerRef.current.scrollHeight;
  }, [filteredLogs, autoScroll]);

  return (
    <section className="panel" aria-labelledby="live-logs-heading">
      <div className="panel__header">
        <div>
          <h2 id="live-logs-heading" className="section-title" style={{ marginBottom: "0.2rem" }}>
            Live Runner Logs
          </h2>
          <p className="page-subtitle" style={{ marginTop: 0 }}>
            {executionId ? (
              <>
                Streaming execution <span className="mono">{executionId}</span>
                {targetName ? (
                  <>
                    {" "}
                    for target <span className="mono">{targetName}</span>
                  </>
                ) : null}
              </>
            ) : (
              "Select a running or recent target execution above to tail runner logs."
            )}
          </p>
        </div>

        <div className="actions">
          <div className="row" role="group" aria-label="Filter log level" style={{ gap: "0.25rem" }}>
            {(["all", "info", "warn", "error"] as const).map((lvl) => (
              <button
                key={lvl}
                type="button"
                className={`btn btn--sm${levelFilter === lvl ? " btn--active" : ""}`}
                onClick={() => setLevelFilter(lvl)}
              >
                {lvl.toUpperCase()}
              </button>
            ))}
          </div>

          <button
            type="button"
            className={`btn btn--sm${autoScroll ? " btn--active" : ""}`}
            onClick={() => setAutoScroll((prev) => !prev)}
            disabled={!executionId}
          >
            {autoScroll ? "Pause Scroll" : "Resume Scroll"}
          </button>

          <button
            type="button"
            className="btn btn--sm"
            onClick={() => setLogs([])}
            disabled={logs.length === 0}
          >
            Clear
          </button>
        </div>
      </div>

      {!executionId ? (
        <div className="state-box">
          <h3 className="state-box__title">No execution selected</h3>
          <p className="state-box__message">
            Choose Tail Runner Logs on any active target node or historical execution cycle to open the SSE stream.
          </p>
        </div>
      ) : (
        <div className="stack" style={{ gap: "0.75rem" }}>
          <div
            className={`banner${
              connectionState === "error"
                ? " banner--error"
                : connectionState === "completed" && completion && !completion.success
                  ? " banner--error"
                  : connectionState === "connected" || connectionState === "completed"
                    ? " banner--info"
                    : ""
            }`}
            role="status"
          >
            <div className="row" style={{ justifyContent: "space-between" }}>
              <span>
                {connectionState === "connecting" && "Connecting to execution log stream..."}
                {connectionState === "connected" && "Connected to live execution log stream."}
                {connectionState === "completed" &&
                  (completion?.success
                    ? "Execution completed successfully. Stream closed."
                    : `Execution failed${completion?.error ? `: ${completion.error}` : "."}`)}
                {connectionState === "error" &&
                  (statusMessage || "Stream connection interrupted.")}
              </span>
              <span className="tabular-nums muted" style={{ fontSize: "0.8rem" }}>
                {filteredLogs.length} / {logs.length} lines
              </span>
            </div>
          </div>

          {progress ? (
            <div className="stack" style={{ gap: "0.35rem" }}>
              <div className="row" style={{ justifyContent: "space-between", fontSize: "0.82rem" }}>
                <span>
                  <strong>{progress.phase || "Running"}</strong>
                  {progress.message ? `: ${progress.message}` : ""}
                </span>
                {typeof progress.percent === "number" ? (
                  <span className="tabular-nums">{progress.percent}%</span>
                ) : null}
              </div>
              {typeof progress.percent === "number" ? (
                <div
                  role="progressbar"
                  aria-valuenow={progress.percent}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  style={{
                    height: "8px",
                    borderRadius: "var(--radius-sm)",
                    background: "var(--bg-subtle)",
                    overflow: "hidden",
                    border: "1px solid var(--border-subtle)",
                  }}
                >
                  <div
                    style={{
                      width: `${Math.min(100, Math.max(0, progress.percent))}%`,
                      height: "100%",
                      background: "var(--accent)",
                    }}
                  />
                </div>
              ) : null}
            </div>
          ) : null}

          <div
            ref={containerRef}
            className="log-viewer"
            role="log"
            aria-live="polite"
            aria-relevant="additions"
          >
            {filteredLogs.length === 0 ? (
              <div className="muted" style={{ padding: "0.5rem 0" }}>
                {logs.length === 0
                  ? "Waiting for runner log entries..."
                  : `No log entries match level "${levelFilter}".`}
              </div>
            ) : (
              filteredLogs.map((entry) => {
                const lvl = normalizeLevel(entry.level);
                const fieldPairs = entry.fields ? Object.entries(entry.fields) : [];
                return (
                  <div key={entry.id} className="log-line">
                    <span className="log-line__ts tabular-nums">{formatLogTime(entry.timestamp)}</span>
                    <span className={`log-line__level--${lvl}`}>{entry.level.toUpperCase()}</span>
                    <span>
                      {entry.message}
                      {fieldPairs.length > 0 ? (
                        <span style={{ color: "#9bb3a7", marginLeft: "0.5rem" }}>
                          {fieldPairs.map(([k, v]) => `${k}=${v}`).join(" ")}
                        </span>
                      ) : null}
                    </span>
                  </div>
                );
              })
            )}
          </div>
        </div>
      )}
    </section>
  );
}
