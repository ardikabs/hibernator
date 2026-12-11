import { describe, expect, it, vi } from "vitest";
import type { ApiClient } from "@/lib/api/client";
import type { Connector, ConnectorSummary } from "@/lib/api/types";
import {
  DEFAULT_CONNECTOR_FILTERS,
  connectorHref,
  connectorReadyBadge,
  connectorTypeLabel,
  connectorUsageCount,
  connectorUsedByLabel,
  deleteBlockedReason,
  extractConnectorNamespaces,
  fetchAllConnectors,
  filterConnectors,
  hasActiveConnectorFilters,
  statusBoardSetupStep,
  summarizeExecutorAccess,
} from "@/lib/views/connectors";

function summary(overrides: Partial<ConnectorSummary>): ConnectorSummary {
  return { kind: "CloudProvider", namespace: "team-a", name: "aws", ready: true, ...overrides };
}

const items: ConnectorSummary[] = [
  summary({ name: "aws-prod", providerType: "aws", message: "credentials verified" }),
  summary({ kind: "K8SCluster", name: "staging", namespace: "team-b", clusterType: "gke", ready: false, message: "timeout" }),
  summary({ kind: "K8SCluster", name: "local", namespace: "hibernator-system", clusterType: "k8s" }),
];

describe("filterConnectors", () => {
  it("returns everything by default", () => {
    expect(filterConnectors(items, DEFAULT_CONNECTOR_FILTERS)).toHaveLength(3);
    expect(hasActiveConnectorFilters(DEFAULT_CONNECTOR_FILTERS)).toBe(false);
  });

  it("filters by search over name, namespace, type and message", () => {
    const f = { ...DEFAULT_CONNECTOR_FILTERS, search: "TIMEOUT" };
    expect(filterConnectors(items, f).map((c) => c.name)).toEqual(["staging"]);
    expect(filterConnectors(items, { ...f, search: "gke" }).map((c) => c.name)).toEqual(["staging"]);
    expect(hasActiveConnectorFilters(f)).toBe(true);
  });

  it("filters by namespace, kind and readiness", () => {
    expect(filterConnectors(items, { ...DEFAULT_CONNECTOR_FILTERS, kind: "K8SCluster" })).toHaveLength(2);
    expect(filterConnectors(items, { ...DEFAULT_CONNECTOR_FILTERS, ready: "notReady" }).map((c) => c.name)).toEqual([
      "staging",
    ]);
    expect(filterConnectors(items, { ...DEFAULT_CONNECTOR_FILTERS, namespace: "hibernator-system" })).toHaveLength(1);
  });

  it("lists namespaces sorted and unique", () => {
    expect(extractConnectorNamespaces([...items, items[0]])).toEqual(["hibernator-system", "team-a", "team-b"]);
  });
});

describe("labels and links", () => {
  it("names the type", () => {
    expect(connectorTypeLabel(items[0])).toBe("AWS");
    expect(connectorTypeLabel(items[1])).toBe("GKE");
    expect(connectorTypeLabel(items[2])).toBe("Kubernetes");
    expect(connectorTypeLabel(summary({ kind: "K8SCluster" }))).toBe("Unknown");
  });

  it("encodes the detail path", () => {
    expect(connectorHref("K8SCluster", "team a", "x/y")).toBe("/connectors/K8SCluster/team%20a/x%2Fy");
  });

  it("summarizes executor access", () => {
    expect(summarizeExecutorAccess(undefined)).toEqual({ allowed: 0, total: 0, label: "Not probed" });
    expect(
      summarizeExecutorAccess([
        { type: "rds", allowed: true },
        { type: "ec2", allowed: false },
        { type: "eks", allowed: true },
      ]),
    ).toEqual({ allowed: 2, total: 3, label: "2 of 3 executors allowed" });
  });
});

describe("deleteBlockedReason", () => {
  const base: Connector = {
    kind: "CloudProvider",
    metadata: { namespace: "team-a", name: "aws" },
    spec: {},
    status: { ready: true },
    ownership: { source: "hibernator", editable: true, reason: "" },
    usage: { references: [], hiddenCount: 0 },
  };

  it("allows deleting an unused, editable connector", () => {
    expect(deleteBlockedReason(base)).toBeUndefined();
  });

  it("explains GitOps ownership and usage", () => {
    expect(
      deleteBlockedReason({ ...base, ownership: { source: "gitops", editable: false, reason: "Managed by Argo CD" } }),
    ).toBe("Managed by Argo CD");
    expect(
      deleteBlockedReason({
        ...base,
        usage: {
          references: [{ kind: "HibernatePlan", namespace: "team-a", name: "nightly", targets: ["db"] }],
          hiddenCount: 2,
        },
      }),
    ).toBe("Used by 3 objects. Remove their references to this connector first.");
    expect(
      deleteBlockedReason({
        ...base,
        usage: { references: [{ kind: "HibernatePlan", namespace: "team-a", name: "nightly" }], hiddenCount: 0 },
      }),
    ).toBe("Used by 1 object. Remove its reference to this connector first.");
  });

  it("does not offer delete when usage could not be determined", () => {
    const unknown: Connector = { ...base, usage: undefined };
    expect(deleteBlockedReason(unknown)).toBe(
      "Usage unavailable: the server could not check what references this connector. Reload to try again.",
    );
  });

  it("still names GitOps ownership first when usage is unknown", () => {
    const unknown: Connector = { ...base, usage: undefined };
    expect(
      deleteBlockedReason({ ...unknown, ownership: { source: "gitops", editable: false, reason: "Managed by Argo CD" } }),
    ).toBe("Managed by Argo CD");
  });
});

describe("connectorUsageCount", () => {
  it("totals visible and hidden references", () => {
    expect(
      connectorUsageCount({
        usage: { references: [{ kind: "HibernatePlan", namespace: "team-a", name: "nightly" }], hiddenCount: 2 },
      }),
    ).toBe(3);
  });

  it("is undefined, not zero, when usage is missing", () => {
    expect(connectorUsageCount({})).toBeUndefined();
  });
});

describe("connectorUsedByLabel", () => {
  it("labels known counts", () => {
    expect(connectorUsedByLabel(0)).toBe("Unused");
    expect(connectorUsedByLabel(1)).toBe("1 reference");
    expect(connectorUsedByLabel(4)).toBe("4 references");
  });

  it("does not call an unknown count unused", () => {
    expect(connectorUsedByLabel(undefined)).toBe("Usage unavailable");
  });
});

describe("statusBoardSetupStep", () => {
  it("asks for a connector until a ready one exists", () => {
    expect(statusBoardSetupStep([])).toBe("connector");
    expect(statusBoardSetupStep([summary({ ready: false })])).toBe("connector");
    expect(statusBoardSetupStep([summary({ ready: false }), summary({ ready: true })])).toBe("plan");
    expect(statusBoardSetupStep([summary({ ready: false, readyReason: "NotInUse" })])).toBe("plan");
    expect(statusBoardSetupStep([summary({ ready: false, readyReason: "AuthFailed" })])).toBe("connector");
  });
});

describe("connectorReadyBadge", () => {
  it("separates failing probes from connectors never probed", () => {
    expect(connectorReadyBadge({ ready: true })).toEqual({ status: "Ready", label: "Ready" });
    expect(connectorReadyBadge({ ready: false })).toEqual({ status: "Pending", label: "Not probed" });
    expect(
      connectorReadyBadge({ ready: false, lastProbeTime: "2026-12-03T10:00:00Z", readyReason: "NotInUse" }),
    ).toEqual({ status: "Pending", label: "Not in use" });
    expect(connectorReadyBadge({ ready: false, lastProbeTime: "2026-12-03T10:00:00Z" })).toEqual({
      status: "Error",
      label: "Not ready",
    });
  });
});

describe("fetchAllConnectors", () => {
  it("walks pages at limit 500 while hasMore is true", async () => {
    const get = vi
      .fn()
      .mockResolvedValueOnce({
        data: {
          items: [summary({ name: "c1" }), summary({ name: "c2" })],
          pagination: { total: 3, limit: 500, offset: 0, hasMore: true },
          summary: { total: 3, ready: 3, notReady: 0 },
          facets: { namespaces: ["team-a"] },
        },
        response: new Response(null, { status: 200 }),
      })
      .mockResolvedValueOnce({
        data: {
          items: [summary({ name: "c3" })],
          pagination: { total: 3, limit: 500, offset: 2, hasMore: false },
          summary: { total: 3, ready: 3, notReady: 0 },
          facets: { namespaces: ["team-a"] },
        },
        response: new Response(null, { status: 200 }),
      });

    const client = { GET: get } as unknown as ApiClient;
    const result = await fetchAllConnectors(client, { kind: "CloudProvider" });

    expect(result.error).toBeUndefined();
    expect(result.status).toBe(200);
    expect(result.items.map((c) => c.name)).toEqual(["c1", "c2", "c3"]);
    expect(get).toHaveBeenNthCalledWith(
      1,
      "/api/v1/connectors",
      expect.objectContaining({ params: { query: { kind: "CloudProvider", limit: 500, offset: 0 } } }),
    );
    expect(get).toHaveBeenNthCalledWith(
      2,
      "/api/v1/connectors",
      expect.objectContaining({ params: { query: { kind: "CloudProvider", limit: 500, offset: 2 } } }),
    );
  });

  it("stops and returns error status on failure", async () => {
    const get = vi.fn().mockResolvedValueOnce({
      error: { code: "forbidden", message: "denied" },
      response: new Response(null, { status: 403 }),
    });
    const client = { GET: get } as unknown as ApiClient;
    const result = await fetchAllConnectors(client);

    expect(result.status).toBe(403);
    expect(result.error).toBeDefined();
    expect(result.items).toEqual([]);
  });
});
