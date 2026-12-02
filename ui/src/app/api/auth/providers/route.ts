import { NextResponse } from "next/server";
import { getEnabledProviders, loadOAuthConfigFromEnv } from "@/lib/auth/providers";

export const dynamic = "force-dynamic";

export async function GET(): Promise<Response> {
  const providers = getEnabledProviders(loadOAuthConfigFromEnv());
  return NextResponse.json({ providers });
}
