import { loadSessionConfig } from "@/lib/auth/session";

// sessionConfigProblem returns why the BFF cannot issue or read sessions, or null when it can.
// The session settings are otherwise first read when a request needs a session, so a missing or
// short BFF_SESSION_SECRET would leave a pod that passes its probes and fails every page. The
// probe route calls this so that pod is never Ready. The message names the variable and never
// carries its value.
export function sessionConfigProblem(env: Record<string, string | undefined> = process.env): string | null {
  try {
    loadSessionConfig(env);
    return null;
  } catch (err) {
    return err instanceof Error ? err.message : "invalid session configuration";
  }
}
