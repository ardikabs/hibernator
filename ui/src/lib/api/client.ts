import createClient from "openapi-fetch";
import type { paths } from "./schema";

export type ApiClient = ReturnType<typeof createClient<paths>>;

export function createBrowserApiClient(baseUrl = ""): ApiClient {
  return createClient<paths>({
    baseUrl,
    credentials: "same-origin",
  });
}

export function createServerApiClient(apiUrl: string, token?: string): ApiClient {
  const headers: Record<string, string> = {};
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  return createClient<paths>({
    baseUrl: apiUrl.replace(/\/+$/, ""),
    headers,
  });
}
