import { authProxyEnabled, loadAuthProxyConfig } from "@/lib/auth/auth-proxy";
import { loadSessionConfig } from "@/lib/auth/session";

// sessionConfigProblem returns why the BFF cannot authenticate requests, or null when it can.
// The settings are otherwise first read when a request needs them, so a missing or short
// BFF_SESSION_SECRET (or an incomplete AUTH_PROXY_* set) would leave a pod that passes its probes
// and fails every page. The probe route calls this so that pod is never Ready. In AuthProxy mode
// no session is issued, so BFF_SESSION_SECRET is not required and the auth proxy settings are
// checked instead. The message names the variable and never carries its value.
export function sessionConfigProblem(env: Record<string, string | undefined> = process.env): string | null {
  try {
    const proxyEnv = env as NodeJS.ProcessEnv;
    if (authProxyEnabled(proxyEnv)) {
      loadAuthProxyConfig(proxyEnv);
    } else {
      loadSessionConfig(env);
    }
    return null;
  } catch (err) {
    return err instanceof Error ? err.message : "invalid session configuration";
  }
}
