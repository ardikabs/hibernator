import { type NextRequest } from "next/server";
import { proxyToApiServer, resolveApiUrl } from "@/lib/proxy/upstream";
import { resolveUpstreamAuth } from "@/lib/proxy/upstream-auth";

export const dynamic = "force-dynamic";
export const runtime = "nodejs";

async function handleProxy(
  request: NextRequest,
  context: { params: Promise<{ path: string[] }> },
): Promise<Response> {
  const { path } = await context.params;

  let upstreamAuth;
  try {
    upstreamAuth = resolveUpstreamAuth();
  } catch {
    // Misconfiguration (for example no session secret) is for the operator's logs, not the browser.
    return Response.json(
      { code: "bff_unavailable", message: "the UI server is not configured to authenticate to hibernator-api" },
      { status: 503 },
    );
  }
  return proxyToApiServer(request, path, {
    apiUrl: resolveApiUrl(),
    upstreamAuth,
  });
}

export async function GET(
  request: NextRequest,
  context: { params: Promise<{ path: string[] }> },
): Promise<Response> {
  return handleProxy(request, context);
}

export async function POST(
  request: NextRequest,
  context: { params: Promise<{ path: string[] }> },
): Promise<Response> {
  return handleProxy(request, context);
}

export async function PUT(
  request: NextRequest,
  context: { params: Promise<{ path: string[] }> },
): Promise<Response> {
  return handleProxy(request, context);
}

export async function DELETE(
  request: NextRequest,
  context: { params: Promise<{ path: string[] }> },
): Promise<Response> {
  return handleProxy(request, context);
}

export async function PATCH(
  request: NextRequest,
  context: { params: Promise<{ path: string[] }> },
): Promise<Response> {
  return handleProxy(request, context);
}
