"use client";

import { usePathname, useSearchParams } from "next/navigation";
import { Suspense } from "react";
import { buildDevLoginHref, buildLoginHref } from "@/lib/auth/cookies";
import type { OAuthProvider } from "@/lib/auth/providers";
import { stripBasePath, withBasePath } from "@/lib/base-path";

interface SignInLinksProps {
  providers: OAuthProvider[];
  // Subjects offered by development sign-in (BFF_DEV_LOGIN); empty when it is off.
  devUsers?: string[];
  basePath?: string;
}

function ProviderLinks({ providers, devUsers = [], basePath = "", returnTo }: SignInLinksProps & { returnTo: string | null }) {
  return (
    <div className="actions">
      {providers.map((provider) => (
        <a key={provider} href={withBasePath(buildLoginHref(provider, returnTo), basePath)} className="btn btn--primary">
          Sign in with {provider === "github" ? "GitHub" : "GitLab"}
        </a>
      ))}
      {devUsers.map((subject) => (
        <a key={subject} href={withBasePath(buildDevLoginHref(subject, returnTo), basePath)} className="btn btn--primary">
          Continue as {subject}
        </a>
      ))}
    </div>
  );
}

function ProviderLinksWithReturnTo({ providers, devUsers, basePath }: SignInLinksProps) {
  const pathname = usePathname();
  const search = useSearchParams().toString();
  // The browser URL carries the prefix once; usePathname may or may not, so normalize first.
  const appPath = stripBasePath(pathname, basePath);
  const browserPath = withBasePath(search ? `${appPath}?${search}` : appPath, basePath);
  return (
    <ProviderLinks providers={providers} devUsers={devUsers} basePath={basePath} returnTo={browserPath} />
  );
}

// The dashboard layout renders the sign-in card in place of any page, so the
// links send the user back to the page they asked for once OAuth completes.
export function SignInLinks({ providers, devUsers, basePath }: SignInLinksProps) {
  return (
    <Suspense fallback={<ProviderLinks providers={providers} devUsers={devUsers} basePath={basePath} returnTo={null} />}>
      <ProviderLinksWithReturnTo providers={providers} devUsers={devUsers} basePath={basePath} />
    </Suspense>
  );
}
