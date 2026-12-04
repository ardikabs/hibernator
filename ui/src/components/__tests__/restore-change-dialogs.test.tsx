import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

// Next.js uses automatic JSX runtime while Vitest's esbuild transform defaults to classic React.createElement.
(globalThis as unknown as { React: typeof React }).React = React;
import { EditStateDialog } from "@/components/restore-explorer/edit-state-dialog";
import { ExclusionDialog } from "@/components/restore-explorer/exclusion-dialog";
import { ChooseResourcesDialog } from "@/components/restore-explorer/choose-resources-dialog";
import { ImportSummary } from "@/components/restore-explorer/import-dialog";
import { ReloadAction } from "@/components/restore-explorer/restore-change-dialog";
import { RemoveResourceDialog } from "@/components/restore-explorer/remove-resource-dialog";
import { ResourceActions } from "@/components/restore-explorer/restore-actions";
import { openRestoreDialog, restoreChangeRequest } from "@/lib/views/restore-explorer";
import { RestoreChangeBanner } from "@/components/restore-explorer/restore-change-banner";
import type { RestoreResource, RestoreTarget } from "@/lib/api/types";

const noop = async () => null;
const allowed = { allowed: true };

const api: RestoreResource = { id: "default/Deployment/api", state: { replicas: 3 }, staleCount: 0, excluded: false };
const worker: RestoreResource = { id: "default/Deployment/worker", state: { replicas: 1 }, staleCount: 0, excluded: true };
const target: RestoreTarget = {
  target: "api-workloads",
  executor: "workloadscaler",
  inPlan: true,
  isLive: true,
  restored: false,
  version: 3,
  resources: [api, worker],
};

describe("RestoreChangeBanner", () => {
  it("warns people who can change restore data", () => {
    const html = renderToStaticMarkup(<RestoreChangeBanner canUpdate />);
    expect(html).toContain("banner--warning");
    expect(html).toContain("Changing restore data is rarely needed.");
    expect(html).toContain("hibernation and wakeup handle this data safely on their own.");
  });

  it("renders nothing for read-only users", () => {
    expect(renderToStaticMarkup(<RestoreChangeBanner canUpdate={false} />)).toBe("");
  });
});

describe("EditStateDialog", () => {
  function render(initialDraft?: string) {
    return renderToStaticMarkup(
      <EditStateDialog
        target="api-workloads"
        resource={api}
        availability={allowed}
        initialDraft={initialDraft}
        onBackup={noop}
        onApply={noop}
        onClose={() => {}}
      />,
    );
  }

  it("shows the parse error and disables Save for an invalid draft", () => {
    const html = render("{ nope");
    expect(html).toContain("Enter valid JSON");
    expect(html).toMatch(/<button[^>]*disabled=""[^>]*>Save state<\/button>/);
  });

  it("disables Save while nothing changed", () => {
    const html = render();
    expect(html).toMatch(/<button[^>]*disabled=""[^>]*>Save state<\/button>/);
    expect(html).toContain("The next wakeup restores this resource with exactly this state.");
  });

  it("enables Save and shows the diff for a changed object", () => {
    const html = render('{"replicas": 5}');
    expect(html).not.toMatch(/<button[^>]*disabled=""[^>]*>Save state<\/button>/);
    expect(html).toContain("restore-diff__line--added");
    expect(html).toContain("restore-diff__line--removed");
  });
});

describe("ExclusionDialog", () => {
  it("states the effect and carries the plan-awake note", () => {
    const html = renderToStaticMarkup(
      <ExclusionDialog
        mode="exclude"
        target="api-workloads"
        resourceId={api.id}
        availability={{ allowed: true, note: "The plan is awake." }}
        onBackup={noop}
        onApply={noop}
        onClose={() => {}}
      />,
    );
    expect(html).toContain("The next wakeup leaves this resource down until someone brings it back.");
    expect(html).toContain("The plan is awake.");
    expect(html).toContain("Export a backup first");
  });
});

describe("ChooseResourcesDialog", () => {
  it("starts with the current markers and nothing to save", () => {
    const html = renderToStaticMarkup(
      <ChooseResourcesDialog target={target} availability={allowed} onBackup={noop} onApply={noop} onClose={() => {}} />,
    );
    expect(html).toContain("0 excluded, 0 included");
    expect(html.match(/type="checkbox"/g)).toHaveLength(2);
  });
});

describe("ImportSummary", () => {
  it("counts added, removed and changed resources", () => {
    const html = renderToStaticMarkup(
      <ImportSummary diff={{ added: ["db-new"], removed: ["db-old"], changed: [] }} />,
    );
    expect(html).toContain("1 added, 1 removed, 0 changed");
    expect(html).toContain("db-new");
    expect(html).toContain("db-old");
  });
});

describe("ResourceActions", () => {
  const props = { availability: allowed, targetInPlan: true, excluded: false, onToggleExcluded() {}, onEditState() {}, onRemove() {} };

  it("keeps Remove behind a menu button, not at the top level", () => {
    const html = renderToStaticMarkup(<ResourceActions {...props} />);
    expect(html).toContain('aria-haspopup="menu"');
    expect(html).toContain("Exclude from next wakeup");
    expect(html).toContain("Edit state");
    // The menu is closed, so the item isn't rendered at all, let alone as a button.
    expect(html).not.toContain("Remove from restore data");
  });

  it("disables the menu button with the reason while changes are refused", () => {
    const html = renderToStaticMarkup(
      <ResourceActions {...props} availability={{ allowed: false, reason: "Wait until the plan finishes hibernating or waking up." }} />,
    );
    expect(html).toMatch(/<button[^>]*title="Wait until the plan finishes[^"]*"[^>]*disabled=""[^>]*aria-haspopup="menu"|<button[^>]*aria-haspopup="menu"[^>]*disabled=""/);
  });
});

describe("RemoveResourceDialog", () => {
  it("talks about restore data, not deleting the live object", () => {
    const html = renderToStaticMarkup(
      <RemoveResourceDialog
        namespace="team-a"
        target="api-workloads"
        resourceId={api.id}
        availability={allowed}
        onBackup={noop}
        onApply={noop}
        onClose={() => {}}
      />,
    );
    expect(html).toContain('Remove <span class="mono">default/Deployment/api</span> from restore data?');
    expect(html).toContain(">Remove from restore data</button>");
    expect(html).toContain("The next wakeup won&#x27;t restore it");
    expect(html).not.toContain("In namespace");
    expect(html).not.toContain("Delete resource");
  });
});

describe("open-time resourceVersion", () => {
  it("sends the version read when the dialog opened, not a later one", () => {
    const opened = openRestoreDialog({ kind: "edit", target: "api-workloads" }, "100");
    // The page reloads in the background and now holds "200"; the dialog still carries "100".
    const request = restoreChangeRequest({ op: "editState", target: "api-workloads", resourceIds: [api.id], state: {} }, opened.resourceVersion);
    expect(request.resourceVersion).toBe("100");
    expect(opened).toMatchObject({ kind: "edit", target: "api-workloads" });
  });
});

describe("ReloadAction", () => {
  const changed = { status: 409, code: "restore_changed", message: "This restore data changed since you opened it." };

  it("offers a reload after the restore data changed", () => {
    const html = renderToStaticMarkup(<ReloadAction error={changed} onReload={() => {}} />);
    expect(html).toContain("Reload and start over");
  });

  it("stays out of the way for other errors", () => {
    expect(renderToStaticMarkup(<ReloadAction error={{ ...changed, code: "plan_busy" }} onReload={() => {}} />)).toBe("");
    expect(renderToStaticMarkup(<ReloadAction error={{ ...changed, status: 400, code: "validation_failed" }} onReload={() => {}} />)).toBe("");
  });

  it("needs somewhere to reload to", () => {
    expect(renderToStaticMarkup(<ReloadAction error={changed} />)).toBe("");
  });
});
