export type SignOutResult = { ok: true } | { ok: false; message: string };

// requestSignOut asks the BFF to clear the session cookie. The caller may only
// refresh the page when it succeeds: after a failure the cookie is still set, so
// a refresh renders the same signed-in (or 401) page and the user gets no
// explanation.
export async function requestSignOut(
  fetchImpl: typeof fetch = fetch,
): Promise<SignOutResult> {
  try {
    const response = await fetchImpl("/api/auth/logout", { method: "POST" });
    if (!response.ok) {
      return { ok: false, message: `Sign out failed (HTTP ${response.status}). Try again.` };
    }
    return { ok: true };
  } catch {
    return { ok: false, message: "Could not reach the server to sign out. Check your connection and try again." };
  }
}
