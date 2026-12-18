"use client";

import { useState } from "react";
import { LOGOUT_PATH } from "@/lib/auth/sign-out";
import { getClientBasePath, withBasePath } from "@/lib/base-path";

// Sign-out is the same in every auth mode: a top-level navigation to the logout endpoint, which tears
// the session down and answers 302 (to the sign-in page, or to the auth proxy's sign-out).
export function navigateToLogout(
  base: string = getClientBasePath(),
  assign: (url: string) => void = (url) => window.location.assign(url),
): void {
  assign(withBasePath(LOGOUT_PATH, base));
}

function useSignOut() {
  const [pending, setPending] = useState(false);

  function signOut() {
    setPending(true);
    navigateToLogout();
  }

  return { pending, signOut };
}

export function SignOutButton() {
  const { pending, signOut } = useSignOut();

  return (
    <button type="button" className="btn" onClick={signOut} disabled={pending}>
      {pending ? "Signing out..." : "Sign out"}
    </button>
  );
}

// SignInAgainButton is the recovery action for a 401 from the API: the BFF cookie can still verify
// locally after the API has stopped accepting what it stands for (for example the UI's ServiceAccount
// is no longer the trusted one), so it ends the session and lets the browser sign in again.
export function SignInAgainButton() {
  const { pending, signOut } = useSignOut();

  return (
    <button type="button" className="btn btn--sm btn--primary" onClick={signOut} disabled={pending}>
      {pending ? "Redirecting..." : "Sign in again"}
    </button>
  );
}

export function ReloadPageButton() {
  return (
    <button type="button" className="btn btn--primary" onClick={() => window.location.reload()}>
      Reload
    </button>
  );
}
