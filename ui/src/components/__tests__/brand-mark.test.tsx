import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { BrandMarkContent } from "@/components/brand-mark";
import { PRODUCT_NAME } from "@/lib/brand";

const savedAssetPrefix = process.env.NEXT_PUBLIC_ASSET_PREFIX;

beforeEach(() => {
  delete process.env.NEXT_PUBLIC_ASSET_PREFIX;
});

afterEach(() => {
  if (savedAssetPrefix === undefined) {
    delete process.env.NEXT_PUBLIC_ASSET_PREFIX;
  } else {
    process.env.NEXT_PUBLIC_ASSET_PREFIX = savedAssetPrefix;
  }
});

describe("BrandMarkContent", () => {
  it("renders public/icon.svg under NEXT_PUBLIC_ASSET_PREFIX when set", () => {
    process.env.NEXT_PUBLIC_ASSET_PREFIX = "/_hibernator";

    const html = renderToStaticMarkup(<BrandMarkContent basePath="/hibernator" />);
    expect(html).toContain('src="/_hibernator/icon.svg"');
    expect(html).toContain(PRODUCT_NAME);
  });

  it("falls back to basePath when NEXT_PUBLIC_ASSET_PREFIX is empty", () => {
    process.env.NEXT_PUBLIC_ASSET_PREFIX = "";

    const html = renderToStaticMarkup(<BrandMarkContent basePath="/hibernator" />);
    expect(html).toContain('src="/hibernator/icon.svg"');
  });

  it("uses root /icon.svg when neither asset prefix nor basePath is set", () => {
    process.env.NEXT_PUBLIC_ASSET_PREFIX = "";

    const html = renderToStaticMarkup(<BrandMarkContent />);
    expect(html).toContain('src="/icon.svg"');
  });
});
