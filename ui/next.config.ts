import type { NextConfig } from "next";
import { resolveAssetPrefix } from "./src/lib/base-path";

// Assets live in a fixed namespace (default /_hibernator) so one image works behind a gateway under
// any user prefix. Next's basePath stays unset: the gateway strips the user prefix before the pod.
// Build with BFF_ASSET_PREFIX=none to serve /_next/* from the root (plain standalone use).
const assetPrefix = resolveAssetPrefix();

const nextConfig: NextConfig = {
  output: "standalone",
  ...(assetPrefix ? { assetPrefix } : {}),
  // Lets the pod answer both /_next/* and <assetPrefix>/_next/*, so the gateway can forward the asset
  // route without stripping it and direct access (port-forward) keeps working.
  async rewrites() {
    if (!assetPrefix) {
      return [];
    }
    return {
      beforeFiles: [{ source: `${assetPrefix}/_next/:path+`, destination: "/_next/:path+" }],
      afterFiles: [],
      fallback: [],
    };
  },
};

export default nextConfig;
