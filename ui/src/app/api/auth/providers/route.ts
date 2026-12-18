import { NextResponse } from "next/server";
import { isAuthProxyMode } from "../session-flow";
import { sessionConfigProblem } from "@/lib/auth/readiness";
import { getEnabledProviders, loadOAuthConfigFromEnv } from "@/lib/auth/providers";

export const dynamic = "force-dynamic";

let reportedProblem: string | null = null;

// The Helm chart points the liveness and readiness probes here, so a configuration the BFF cannot
// serve with fails the probes instead of showing up as errors on the first sign-in.
export async function GET(): Promise<Response> {
  const problem = sessionConfigProblem();
  if (problem) {
    if (problem !== reportedProblem) {
      reportedProblem = problem;
      console.error(`hibernator-ui is misconfigured: ${problem}`);
    }
    return NextResponse.json({ code: "misconfigured", message: problem }, { status: 503 });
  }
  reportedProblem = null;

  if (isAuthProxyMode()) {
    return NextResponse.json({ providers: [], mode: "auth-proxy" });
  }
  const providers = getEnabledProviders(loadOAuthConfigFromEnv());
  return NextResponse.json({ providers });
}
