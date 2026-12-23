import type { NextConfig } from "next";
import { PUBLIC_ICON_PATHS, resolveAssetPrefix } from "./src/lib/base-path";

// Assets live in a fixed namespace (default /_hibernator) so one image works behind a gateway under
// any user prefix. Next's basePath stays unset: the gateway strips the user prefix before the pod.
// Build with BFF_ASSET_PREFIX=none to serve /_next/* from the root (plain standalone use).
const assetPrefix = resolveAssetPrefix();

const nextConfig: NextConfig = {
  output: "standalone",
  ...(assetPrefix ? { assetPrefix } : {}),
  // Inline the build-time asset prefix so server/client code (e.g. root layout icon links) uses the
  // exact namespace baked into the image without needing BFF_ASSET_PREFIX in the runtime container.
  env: {
    NEXT_PUBLIC_ASSET_PREFIX: assetPrefix,
  },
  // Lets the pod answer both /_next/* (and /icon.svg etc.) and <assetPrefix>/*, so the gateway can
  // forward the asset route without stripping it and direct access (port-forward) keeps working.
  async rewrites() {
    if (!assetPrefix) {
      return [];
    }
    return {
      beforeFiles: [
        { source: `${assetPrefix}/_next/:path+`, destination: "/_next/:path+" },
        ...PUBLIC_ICON_PATHS.map((iconPath) => ({
          source: `${assetPrefix}${iconPath}`,
          destination: iconPath,
        })),
      ],
      afterFiles: [],
      fallback: [],
    };
  },
};

export default nextConfig;
