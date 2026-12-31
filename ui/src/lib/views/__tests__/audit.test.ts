import { describe, expect, it } from "vitest";
import type { AuditEntry, CurrentUserResponse } from "@/lib/api/types";
import {
  DEFAULT_AUDIT_FILTERS,
  auditOutcomeLabel,
  auditOutcomeTone,
  auditResourceHref,
  auditSourceFilterLabel,
  auditSourceLabel,
  buildAuditExportHref,
  buildAuditQueryParams,
  canReadAudit,
  computeAuditFromIso,
  formatAuditStoreSummary,
  formatWebhookCaptureSummary,
  hasActiveAuditFilters,
  isDeletedAuditEntry,
  parseAuditDownloadFilename,
} from "@/lib/views/audit";

function makeMe(
  rules: CurrentUserResponse["permissions"]["rules"],
): CurrentUserResponse {
  return {
    subject: "github:alice",
    email: "alice@example.com",
    groups: ["platform"],
    roles: [],
    permissions: {
      rules,
    },
  };
}

function makeEntry(overrides: Partial<AuditEntry> = {}): AuditEntry {
  return {
    id: "aud-1",
    timestamp: "2026-12-31T10:00:00.000Z",
    source: "api",
    outcome: "allowed",
    actor: "github:alice",
    actorEmail: "alice@example.com",
    actorGroups: ["platform"],
    action: "plan.suspend",
    resourceKind: "HibernatePlan",
    namespace: "staging",
    name: "web-app",
    summary: "Suspended plan web-app",
    ...overrides,
  };
}

describe("canReadAudit", () => {
  it("returns false when user is null, undefined, or has no audit:get rule", () => {
    expect(canReadAudit(null)).toBe(false);
    expect(canReadAudit(undefined)).toBe(false);
    expect(canReadAudit(makeMe([]))).toBe(false);
    expect(
      canReadAudit(
        makeMe([
          { resource: "statusboard", actions: ["get"], scope: "*/*" },
          { resource: "plans", actions: ["get", "list"], scope: "*/*" },
        ]),
      ),
    ).toBe(false);
    expect(
      canReadAudit(makeMe([{ resource: "audit", actions: ["list"], scope: "*/*" }])),
    ).toBe(false);
  });

  it("returns true when permissions include audit:get", () => {
    expect(
      canReadAudit(
        makeMe([
          { resource: "statusboard", actions: ["get"], scope: "*/*" },
          { resource: "audit", actions: ["get"], scope: "*/*" },
        ]),
      ),
    ).toBe(true);
  });
});

describe("audit filters and query builders", () => {
  const now = new Date("2026-12-31T12:00:00.000Z");

  it("detects active filters relative to DEFAULT_AUDIT_FILTERS", () => {
    expect(hasActiveAuditFilters(DEFAULT_AUDIT_FILTERS)).toBe(false);
    expect(hasActiveAuditFilters({ ...DEFAULT_AUDIT_FILTERS, search: "   " })).toBe(false);
    expect(hasActiveAuditFilters({ ...DEFAULT_AUDIT_FILTERS, search: "alice" })).toBe(true);
    expect(hasActiveAuditFilters({ ...DEFAULT_AUDIT_FILTERS, source: "kubernetes" })).toBe(true);
    expect(hasActiveAuditFilters({ ...DEFAULT_AUDIT_FILTERS, outcome: "denied" })).toBe(true);
    expect(
      hasActiveAuditFilters({ ...DEFAULT_AUDIT_FILTERS, resourceKind: "HibernatePlan" }),
    ).toBe(true);
    expect(hasActiveAuditFilters({ ...DEFAULT_AUDIT_FILTERS, namespace: "staging" })).toBe(true);
    expect(hasActiveAuditFilters({ ...DEFAULT_AUDIT_FILTERS, range: "24h" })).toBe(true);
    expect(hasActiveAuditFilters({ ...DEFAULT_AUDIT_FILTERS, range: "all" })).toBe(true);
  });

  it("computes RFC3339 lower bounds for relative ranges and omits bound for all", () => {
    expect(computeAuditFromIso("24h", now)).toBe("2026-12-30T12:00:00.000Z");
    expect(computeAuditFromIso("7d", now)).toBe("2026-12-24T12:00:00.000Z");
    expect(computeAuditFromIso("30d", now)).toBe("2026-12-01T12:00:00.000Z");
    expect(computeAuditFromIso("all", now)).toBeUndefined();
  });

  it("builds query parameters omitting empty filters and including pagination", () => {
    expect(
      buildAuditQueryParams(DEFAULT_AUDIT_FILTERS, { limit: 50, offset: 0 }, now),
    ).toEqual({
      limit: 50,
      offset: 0,
      from: "2026-12-24T12:00:00.000Z",
    });

    expect(
      buildAuditQueryParams(
        {
          search: "  argocd  ",
          source: "kubernetes",
          outcome: "denied",
          resourceKind: "HibernatePlan",
          namespace: "prod",
          range: "24h",
        },
        { limit: 50, offset: 100 },
        now,
      ),
    ).toEqual({
      limit: 50,
      offset: 100,
      search: "argocd",
      source: "kubernetes",
      outcome: "denied",
      resourceKind: "HibernatePlan",
      namespace: "prod",
      from: "2026-12-30T12:00:00.000Z",
    });

    expect(
      buildAuditQueryParams(
        { ...DEFAULT_AUDIT_FILTERS, range: "all" },
        { limit: 25, offset: 25 },
        now,
      ),
    ).toEqual({
      limit: 25,
      offset: 25,
    });
  });

  it("builds export hrefs for CSV and JSON with active filters and basePath", () => {
    const csvHref = buildAuditExportHref(
      {
        search: "web-app",
        source: "api",
        outcome: "failed",
        resourceKind: "HibernatePlan",
        namespace: "staging",
        range: "24h",
      },
      "csv",
      "/hibernator",
      now,
    );
    const parsedCsv = new URL(csvHref, "https://console.example");
    expect(parsedCsv.pathname).toBe("/hibernator/api/v1/audit/export");
    expect(parsedCsv.searchParams.get("format")).toBe("csv");
    expect(parsedCsv.searchParams.get("search")).toBe("web-app");
    expect(parsedCsv.searchParams.get("source")).toBe("api");
    expect(parsedCsv.searchParams.get("outcome")).toBe("failed");
    expect(parsedCsv.searchParams.get("resourceKind")).toBe("HibernatePlan");
    expect(parsedCsv.searchParams.get("namespace")).toBe("staging");
    expect(parsedCsv.searchParams.get("from")).toBe("2026-12-30T12:00:00.000Z");

    const jsonHref = buildAuditExportHref(
      { ...DEFAULT_AUDIT_FILTERS, range: "all" },
      "json",
      "",
      now,
    );
    expect(jsonHref).toBe("/api/v1/audit/export?format=json");
  });
});

describe("auditResourceHref and deleted detection", () => {
  it("builds valid detail routes for supported non-deleted resources", () => {
    expect(
      auditResourceHref(
        makeEntry({
          resourceKind: "HibernatePlan",
          namespace: "staging",
          name: "web-app",
          action: "plan.update",
        }),
      ),
    ).toBe("/plans/staging/web-app");

    expect(
      auditResourceHref(
        makeEntry({
          resourceKind: "CloudProvider",
          namespace: "infra",
          name: "aws-prod",
          action: "connector.create",
        }),
      ),
    ).toBe("/connectors/CloudProvider/infra/aws-prod");

    expect(
      auditResourceHref(
        makeEntry({
          resourceKind: "K8SCluster",
          namespace: "infra",
          name: "eks-main",
          action: "connector.update",
        }),
      ),
    ).toBe("/connectors/K8SCluster/infra/eks-main");

    expect(
      auditResourceHref(
        makeEntry({
          resourceKind: "ScheduleException",
          namespace: "staging",
          name: "release-freeze",
          action: "exception.create",
        }),
      ),
    ).toBe("/exceptions?namespace=staging&search=release-freeze");
  });

  it("returns null for deleted resources, HibernateNotification, or incomplete resource metadata", () => {
    expect(isDeletedAuditEntry(makeEntry({ action: "delete" }))).toBe(true);
    expect(isDeletedAuditEntry(makeEntry({ action: "DELETE" }))).toBe(true);
    expect(isDeletedAuditEntry(makeEntry({ action: "plan.delete" }))).toBe(true);
    expect(isDeletedAuditEntry(makeEntry({ action: "plan.update" }))).toBe(false);

    expect(auditResourceHref(makeEntry({ action: "plan.delete" }))).toBeNull();
    expect(auditResourceHref(makeEntry({ action: "delete" }))).toBeNull();
    expect(auditResourceHref(makeEntry({ action: "DELETE" }))).toBeNull();
    expect(
      auditResourceHref(
        makeEntry({
          resourceKind: "HibernateNotification",
          namespace: "staging",
          name: "slack-alerts",
          action: "update",
        }),
      ),
    ).toBeNull();
    expect(
      auditResourceHref(
        makeEntry({
          resourceKind: undefined,
          namespace: undefined,
          name: undefined,
          action: "audit.get",
        }),
      ),
    ).toBeNull();
    expect(
      auditResourceHref(makeEntry({ namespace: "staging", name: undefined })),
    ).toBeNull();
  });

  it("does not mark denied or failed delete attempts as deleted and keeps their resource link", () => {
    const deniedDelete = makeEntry({ action: "plan.delete", outcome: "denied" });
    const failedDelete = makeEntry({ action: "delete", outcome: "failed" });

    expect(isDeletedAuditEntry(deniedDelete)).toBe(false);
    expect(isDeletedAuditEntry(failedDelete)).toBe(false);
    expect(auditResourceHref(deniedDelete)).toBe("/plans/staging/web-app");
    expect(auditResourceHref(failedDelete)).toBe("/plans/staging/web-app");
  });

  it("returns null for denied or failed create attempts so dead 404 links are not rendered", () => {
    expect(
      auditResourceHref(makeEntry({ action: "plan.create", outcome: "denied" })),
    ).toBeNull();
    expect(
      auditResourceHref(makeEntry({ action: "plan.create", outcome: "failed" })),
    ).toBeNull();
    expect(
      auditResourceHref(makeEntry({ action: "create", outcome: "denied" })),
    ).toBeNull();
    expect(
      auditResourceHref(makeEntry({ action: "CREATE", outcome: "failed" })),
    ).toBeNull();
    expect(
      auditResourceHref(makeEntry({ action: "plan.create", outcome: "allowed" })),
    ).toBe("/plans/staging/web-app");
  });

  it("parses download filenames from Content-Disposition with safe fallback", () => {
    expect(
      parseAuditDownloadFilename(
        'attachment; filename="hibernator-audit-2026-12-31.csv"',
        "hibernator-audit.csv",
      ),
    ).toBe("hibernator-audit-2026-12-31.csv");
    expect(
      parseAuditDownloadFilename(
        "attachment; filename=audit.json",
        "hibernator-audit.json",
      ),
    ).toBe("audit.json");
    expect(parseAuditDownloadFilename(null, "hibernator-audit.csv")).toBe(
      "hibernator-audit.csv",
    );
    expect(
      parseAuditDownloadFilename('attachment; filename="../../evil.csv"', "hibernator-audit.csv"),
    ).toBe("....evil.csv");
  });
});

describe("audit labels and store summaries", () => {
  it("formats outcome and source labels cleanly", () => {
    expect(auditOutcomeLabel("allowed")).toBe("Allowed");
    expect(auditOutcomeLabel("denied")).toBe("Denied");
    expect(auditOutcomeLabel("failed")).toBe("Failed");
    expect(auditOutcomeTone("denied")).toBe("denied");

    expect(auditSourceLabel("api")).toBe("Web UI");
    expect(auditSourceLabel("kubernetes")).toBe("K8s API");
    expect(auditSourceFilterLabel("api")).toBe("Web Console / API");
    expect(auditSourceFilterLabel("kubernetes")).toBe("Kubernetes API");
  });

  it("formats storage and webhook capture summaries honestly", () => {
    expect(
      formatAuditStoreSummary({
        backend: "valkey",
        capacity: 10000,
        retentionDays: 30,
        webhookCaptureEnabled: true,
      }),
    ).toBe("Valkey · up to 10,000 entries (30d)");

    expect(
      formatAuditStoreSummary({
        backend: "memory",
        capacity: 1000,
        retentionDays: 0,
        webhookCaptureEnabled: false,
      }),
    ).toBe("In-memory · up to 1,000 entries (single replica, resets on restart)");

    expect(
      formatWebhookCaptureSummary({
        backend: "valkey",
        capacity: 10000,
        retentionDays: 30,
        webhookCaptureEnabled: true,
      }),
    ).toBe("K8s API capture active");

    expect(
      formatWebhookCaptureSummary({
        backend: "memory",
        capacity: 1000,
        retentionDays: 0,
        webhookCaptureEnabled: false,
      }),
    ).toBe("K8s API capture off (webhook disabled)");
  });
});
