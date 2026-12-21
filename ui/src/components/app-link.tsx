"use client";

import Link from "next/link";
import type { ComponentProps } from "react";
import { withBasePathHref } from "@/lib/base-path";
import { useBasePath } from "./base-path-context";

// Drop-in for next/link: root-relative string hrefs gain the gateway sub-path. External, hash,
// protocol-relative and relative hrefs are left alone.
export function AppLink({ href, ...rest }: ComponentProps<typeof Link>) {
  const basePath = useBasePath();
  return <Link href={withBasePathHref(href, basePath)} {...rest} />;
}
