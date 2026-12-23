import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

let requestHeaders = new Headers();
const headersSpy = vi.fn(async () => requestHeaders);

vi.mock("next/headers", () => ({
  headers: () => headersSpy(),
}));
vi.mock("next/font/google", () => ({
  Atkinson_Hyperlegible_Mono: () => ({ variable: "--font-mono" }),
  Atkinson_Hyperlegible_Next: () => ({ variable: "--font-sans" }),
}));
vi.mock("@/app/globals.css", () => ({}));

import { generateMetadata } from "@/app/layout";

const savedAssetPrefix = process.env.NEXT_PUBLIC_ASSET_PREFIX;
const savedBasePath = process.env.BFF_BASE_PATH;

beforeEach(() => {
  requestHeaders = new Headers();
  headersSpy.mockClear();
  delete process.env.NEXT_PUBLIC_ASSET_PREFIX;
  delete process.env.BFF_BASE_PATH;
});

afterEach(() => {
  if (savedAssetPrefix === undefined) {
    delete process.env.NEXT_PUBLIC_ASSET_PREFIX;
  } else {
    process.env.NEXT_PUBLIC_ASSET_PREFIX = savedAssetPrefix;
  }
  if (savedBasePath === undefined) {
    delete process.env.BFF_BASE_PATH;
  } else {
    process.env.BFF_BASE_PATH = savedBasePath;
  }
});

describe("root layout generateMetadata", () => {
  it("serves icons under the fixed asset prefix when configured, without depending on X-Forwarded-Prefix", async () => {
    process.env.NEXT_PUBLIC_ASSET_PREFIX = "/_hibernator";
    requestHeaders = new Headers({ "x-forwarded-prefix": "/hibernator" });

    const meta = await generateMetadata();
    expect(meta.icons).toEqual({
      icon: [
        { url: "/_hibernator/favicon.ico", sizes: "any" },
        { url: "/_hibernator/icon.svg", type: "image/svg+xml" },
      ],
      apple: [{ url: "/_hibernator/apple-icon.png" }],
    });
    expect(headersSpy).not.toHaveBeenCalled();
  });

  it("supports a custom asset prefix", async () => {
    process.env.NEXT_PUBLIC_ASSET_PREFIX = "/assets/hibernator/";

    const meta = await generateMetadata();
    expect(meta.icons).toEqual({
      icon: [
        { url: "/assets/hibernator/favicon.ico", sizes: "any" },
        { url: "/assets/hibernator/icon.svg", type: "image/svg+xml" },
      ],
      apple: [{ url: "/assets/hibernator/apple-icon.png" }],
    });
  });

  it("falls back to X-Forwarded-Prefix when built with no asset prefix", async () => {
    process.env.NEXT_PUBLIC_ASSET_PREFIX = "";
    requestHeaders = new Headers({ "x-forwarded-prefix": "/hibernator" });

    const meta = await generateMetadata();
    expect(meta.icons).toEqual({
      icon: [
        { url: "/hibernator/favicon.ico", sizes: "any" },
        { url: "/hibernator/icon.svg", type: "image/svg+xml" },
      ],
      apple: [{ url: "/hibernator/apple-icon.png" }],
    });
  });

  it("serves root icon paths when both asset prefix and base path are empty", async () => {
    process.env.NEXT_PUBLIC_ASSET_PREFIX = "";

    const meta = await generateMetadata();
    expect(meta.icons).toEqual({
      icon: [
        { url: "/favicon.ico", sizes: "any" },
        { url: "/icon.svg", type: "image/svg+xml" },
      ],
      apple: [{ url: "/apple-icon.png" }],
    });
  });
});
