"use client";

import { useRouter } from "next/navigation";
import { useState } from "react";
import { requestSignOut } from "@/lib/auth/sign-out";

// Clearing the token cookie and refreshing makes the dashboard layout render the
// sign-in card, whose links return the user to the current page.
function useSignOut() {
  const router = useRouter();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function signOut() {
    setPending(true);
    setError(null);
    try {
      const result = await requestSignOut();
      if (result.ok) {
        router.refresh();
      } else {
        setError(result.message);
      }
    } finally {
      setPending(false);
    }
  }

  return { pending, error, signOut };
}

export function SignOutButton() {
  const { pending, error, signOut } = useSignOut();

  return (
    <>
      <button type="button" className="btn" onClick={signOut} disabled={pending}>
        {pending ? "Signing out..." : "Sign out"}
      </button>
      {error ? <span role="alert" className="banner banner--error">{error}</span> : null}
    </>
  );
}

// SignInAgainButton is the recovery action for a 401 from the API: the BFF
// cookie can still verify locally after the API has stopped accepting what it stands for
// (for example the UI's ServiceAccount is no longer the trusted one).
export function SignInAgainButton() {
  const { pending, error, signOut } = useSignOut();

  return (
    <>
      <button type="button" className="btn btn--sm btn--primary" onClick={signOut} disabled={pending}>
        {pending ? "Redirecting..." : "Sign in again"}
      </button>
      {error ? <span role="alert" className="banner banner--error">{error}</span> : null}
    </>
  );
}
