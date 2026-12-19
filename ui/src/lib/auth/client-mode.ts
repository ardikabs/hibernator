export type AuthMode = "session" | "auth-proxy";

let clientAuthMode: AuthMode = "session";

// Browser-only runtime value for non-React callers (API client, refresh, stream recovery). Written by
// BasePathProvider behind a window guard, never during a server render.
export function setClientAuthMode(mode: AuthMode): void {
  clientAuthMode = mode;
}

export function getClientAuthMode(): AuthMode {
  return clientAuthMode;
}
