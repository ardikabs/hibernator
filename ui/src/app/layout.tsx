import type { Metadata } from "next";
import { Atkinson_Hyperlegible_Mono, Atkinson_Hyperlegible_Next } from "next/font/google";
import { headers } from "next/headers";
import { ThemeProvider } from "@/components/theme-context";
import { normalizeBasePath, resolveBasePath, withBasePath } from "@/lib/base-path";
import { PRODUCT_NAME } from "@/lib/brand";
import { THEME_INIT_SCRIPT } from "@/lib/theme";
import "./globals.css";

// Atkinson Hyperlegible was drawn for legibility first, which is the job of an operations
// console. next/font downloads it at build time and serves it from this app.
const sans = Atkinson_Hyperlegible_Next({ subsets: ["latin", "latin-ext"], variable: "--font-sans", display: "swap", adjustFontFallback: false });
const mono = Atkinson_Hyperlegible_Mono({ subsets: ["latin", "latin-ext"], variable: "--font-mono", display: "swap", adjustFontFallback: false });

// The tab icons live in public/ (icon.svg, favicon.ico, apple-icon.png). Serve them under the
// fixed asset prefix (default /_hibernator) when configured so they ride the unauthenticated
// static-asset route behind any gateway prefix; fall back to the request base path when built
// with BFF_ASSET_PREFIX=none.
export async function generateMetadata(): Promise<Metadata> {
  const iconBase = normalizeBasePath(process.env.NEXT_PUBLIC_ASSET_PREFIX) || resolveBasePath(await headers());
  return {
    title: { default: PRODUCT_NAME, template: `%s · ${PRODUCT_NAME}` },
    description: "Fleet status, schedules and exceptions for Hibernator-managed infrastructure",
    applicationName: PRODUCT_NAME,
    icons: {
      icon: [
        { url: withBasePath("/favicon.ico", iconBase), sizes: "any" },
        { url: withBasePath("/icon.svg", iconBase), type: "image/svg+xml" },
      ],
      apple: [{ url: withBasePath("/apple-icon.png", iconBase) }],
    },
  };
}

export default function RootLayout({
  children,
}: Readonly<{
  children: React.ReactNode;
}>) {
  return (
    // suppressHydrationWarning: the script below sets data-theme on <html> before React loads.
    <html lang="en" className={`${sans.variable} ${mono.variable}`} suppressHydrationWarning>
      <head>
        <script dangerouslySetInnerHTML={{ __html: THEME_INIT_SCRIPT }} />
      </head>
      <body>
        <ThemeProvider>{children}</ThemeProvider>
      </body>
    </html>
  );
}
