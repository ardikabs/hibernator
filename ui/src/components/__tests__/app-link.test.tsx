import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";

(globalThis as unknown as { React: typeof React }).React = React;

const router = {
  push: vi.fn(),
  replace: vi.fn(),
  prefetch: vi.fn(),
  back: vi.fn(),
  forward: vi.fn(),
  refresh: vi.fn(),
};
vi.mock("next/navigation", () => ({ useRouter: () => router }));

import { AppLink } from "@/components/app-link";
import { BasePathProvider } from "@/components/base-path-context";
import { useAppRouter } from "@/components/use-app-router";
import { getClientBasePath, setClientBasePath } from "@/lib/base-path";

function link(href: string, base?: string): string {
  const el = <AppLink href={href}>x</AppLink>;
  return renderToStaticMarkup(base === undefined ? el : <BasePathProvider basePath={base}>{el}</BasePathProvider>);
}

describe("AppLink", () => {
  it("leaves hrefs untouched without a base path", () => {
    expect(link("/plans/a/b")).toContain('href="/plans/a/b"');
    expect(link("/plans/a/b", "")).toContain('href="/plans/a/b"');
  });

  it("prefixes root-relative hrefs under a sub-path, query included", () => {
    expect(link("/", "/hibernator")).toContain('href="/hibernator"');
    expect(link("/plans/a/b", "/hibernator")).toContain('href="/hibernator/plans/a/b"');
    expect(link("/exceptions/new?plan=x", "/hibernator")).toContain('href="/hibernator/exceptions/new?plan=x"');
  });

  it("does not touch external, hash, protocol-relative or relative hrefs", () => {
    for (const href of ["https://example.com/a", "#top", "//cdn.example.com/a", "edit", "../x"]) {
      expect(link(href, "/hibernator")).toContain(`href="${href}"`);
    }
  });

  it("normalizes an unsafe base path to none", () => {
    expect(link("/a", "/../etc")).toContain('href="/a"');
  });
});

describe("AppLink with UrlObject hrefs", () => {
  it("prefixes an absolute internal pathname and leaves other objects alone", () => {
    const render = (href: React.ComponentProps<typeof AppLink>["href"]) =>
      renderToStaticMarkup(
        <BasePathProvider basePath="/hibernator">
          <AppLink href={href}>x</AppLink>
        </BasePathProvider>,
      );
    expect(render({ pathname: "/plans/a", query: { q: "1" } })).toContain('href="/hibernator/plans/a?q=1"');
    expect(render({ pathname: "//cdn.example.com/a" })).toContain('href="//cdn.example.com/a"');
    expect(render({ pathname: "relative" })).toContain('href="relative"');
  });
});

describe("BasePathProvider", () => {
  it("does not write the browser runtime value during a server render", () => {
    setClientBasePath("");
    link("/a", "/hibernator");
    expect(getClientBasePath()).toBe("");
  });
});

function renderRouter(base: string): ReturnType<typeof useAppRouter> {
  let captured: ReturnType<typeof useAppRouter> | undefined;
  function Probe() {
    captured = useAppRouter();
    return null;
  }
  renderToStaticMarkup(
    <BasePathProvider basePath={base}>
      <Probe />
    </BasePathProvider>,
  );
  return captured!;
}

describe("useAppRouter", () => {
  it("prefixes push, replace and prefetch under a sub-path", () => {
    const r = renderRouter("/hibernator");
    r.push("/plans/a/b");
    r.replace("/plans/a/b/restore?target=t", { scroll: false });
    r.prefetch("/connectors");
    expect(router.push).toHaveBeenCalledWith("/hibernator/plans/a/b", undefined);
    expect(router.replace).toHaveBeenCalledWith("/hibernator/plans/a/b/restore?target=t", { scroll: false });
    expect(router.prefetch).toHaveBeenCalledWith("/hibernator/connectors", undefined);
  });

  it("passes paths through unchanged with no base path, and leaves external urls alone", () => {
    router.push.mockClear();
    const r = renderRouter("");
    r.push("/connectors");
    expect(router.push).toHaveBeenCalledWith("/connectors", undefined);
    const p = renderRouter("/hibernator");
    p.push("https://example.com/x");
    expect(router.push).toHaveBeenLastCalledWith("https://example.com/x", undefined);
  });

  it("passes refresh, back and forward straight through", () => {
    const r = renderRouter("/hibernator");
    r.refresh();
    r.back();
    r.forward();
    expect(router.refresh).toHaveBeenCalled();
    expect(router.back).toHaveBeenCalled();
    expect(router.forward).toHaveBeenCalled();
  });
});
