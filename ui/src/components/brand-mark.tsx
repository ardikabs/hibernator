import { normalizeBasePath, withBasePath } from "@/lib/base-path";
import { PRODUCT_NAME } from "@/lib/brand";

export interface BrandMarkProps {
  basePath?: string;
}

// Served from public/icon.svg (the single source of truth shared with the browser tab icons).
// Prefers NEXT_PUBLIC_ASSET_PREFIX (default /_hibernator) so it rides the unauthenticated static
// asset route behind any gateway prefix, falling back to basePath when built with BFF_ASSET_PREFIX=none.
export function BrandGlyph({ basePath = "" }: BrandMarkProps = {}) {
  const iconBase = normalizeBasePath(process.env.NEXT_PUBLIC_ASSET_PREFIX) || normalizeBasePath(basePath);
  return (
    // eslint-disable-next-line @next/next/no-img-element -- static public SVG icon served under assetPrefix/basePath
    <img
      className="brand-mark__glyph"
      src={withBasePath("/icon.svg", iconBase)}
      width={22}
      height={22}
      alt=""
      aria-hidden="true"
    />
  );
}

export function BrandMarkContent({ basePath = "" }: BrandMarkProps = {}) {
  return (
    <>
      <BrandGlyph basePath={basePath} />
      <span>{PRODUCT_NAME}</span>
    </>
  );
}
