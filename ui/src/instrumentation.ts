export async function register(): Promise<void> {
  if (process.env.NEXT_RUNTIME !== "nodejs") {
    return;
  }
  const { loadAuthProxyConfig } = await import("@/lib/auth/auth-proxy");
  loadAuthProxyConfig();
}
