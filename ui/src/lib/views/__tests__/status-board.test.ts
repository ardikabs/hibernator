import { describe, expect, it } from "vitest";
import type { StatusBoardItem } from "@/lib/api/types";
import { getTeamLabel } from "@/lib/views/status-board";

function itemWithLabels(labels?: Record<string, string>): StatusBoardItem {
  return { labels } as StatusBoardItem;
}

describe("getTeamLabel", () => {
  it("prefers the hibernator team label over the plain team label", () => {
    expect(
      getTeamLabel(itemWithLabels({ "hibernator.ardikabs.com/team": "payments", team: "platform" })),
    ).toBe("payments");
  });

  it("falls back to the plain team label", () => {
    expect(getTeamLabel(itemWithLabels({ team: " platform " }))).toBe("platform");
  });

  it("skips an empty hibernator team label instead of reporting no team", () => {
    expect(
      getTeamLabel(itemWithLabels({ "hibernator.ardikabs.com/team": " ", team: "platform" })),
    ).toBe("platform");
  });

  it("ignores app.kubernetes.io/part-of, which D11 stamps on every plan", () => {
    expect(getTeamLabel(itemWithLabels({ "app.kubernetes.io/part-of": "hibernator" }))).toBe("");
  });

  it("returns an empty string when the item has no labels", () => {
    expect(getTeamLabel(itemWithLabels(undefined))).toBe("");
  });
});
