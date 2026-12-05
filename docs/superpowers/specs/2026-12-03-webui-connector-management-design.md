# Web UI: Connector Management

Date: 2026-12-03
Status: approved, implemented on `feat/webui` (beads `hib-4o0`)

## Intent

Every executor except `noop` needs a connector: a `CloudProvider` (AWS today) or a
`K8SCluster` (EKS, GKE or any Kubernetes API). The controller already probes each connector
and records whether it is ready and which executors it may run, but the console only showed
connectors inside the plan form's picker. Operators setting up Hibernator for the first time
landed on an empty status board with no way forward from the console.

This change makes connectors first-class in the console: see their probe health, create
them, edit them and delete them, with the console refusing to delete one a plan still uses.

## Goals

- A Connectors page, right after Status Board, listing every connector the caller may see,
  with kind, type, ready state, probe message, last probe time, per-executor access and how
  many plans use it.
- A detail page with the spec, probe status and conditions, executor access, the plans that
  use the connector, and Edit, Delete, Copy YAML and Download YAML.
- A form to create and edit both kinds, with only the fields for the chosen type, a YAML
  preview, and `hibernator-system` as the default namespace.
- API endpoints for get, create, update and delete, guarded by Casbin like plans and
  exceptions, and by the same GitOps ownership rule (D10).
- Delete protection: the API refuses to delete a connector that a HibernatePlan target (or,
  for a CloudProvider, a K8SCluster `providerRef`) still references.
- When there are no plans, the status board tells people to create a connector first, or a
  plan once a ready connector exists.

## Non-goals

- Creating, reading or showing Secret contents. See below.
- An admission-webhook check on DELETE. See below.
- New connector types. The form covers what the CRDs support today.

## Anti-goals

- A console that can silently break running plans by deleting the connector they depend on.
- A console that becomes a place where cloud credentials are typed in or displayed.

## Why secrets stay out of the console

Connectors authenticate with a Kubernetes Secret (a kubeconfig, or static AWS keys) or with
the runner's ServiceAccount (IRSA, in-cluster). The console references a Secret by name and
namespace only; `hibernator-api` never reads, writes or returns a Secret. That keeps
credentials in whatever already manages them (External Secrets, Sealed Secrets, a vault
operator, `kubectl`), keeps the API server's RBAC free of `secrets` permissions, and means a
compromised or misused console session cannot exfiltrate credentials. The form's help text
says so.

## Why delete protection is console-side only

The admission webhook only validates CREATE and UPDATE today, and only for CloudProvider.
Adding a DELETE check there would protect every route (kubectl, Argo CD, Flux), but it
changes cluster behavior: a GitOps prune that removes a connector before the plans that use
it would fail until the plans are gone, and the ordering of a GitOps sync is not always under
the operator's control. That is a decision for the cluster operator, not a side effect of a
UI feature, so it is deferred. The console check covers the console and any API client;
kubectl and GitOps deletes still go through.

## Design

### API

- `GET /api/v1/connectors` keeps listing summaries and gains `usedByCount`.
- `POST /api/v1/connectors` creates a connector. The kind is in the body, as plans and
  exceptions create on their collection path.
- `GET`, `PUT` and `DELETE /api/v1/connectors/{kind}/{namespace}/{name}`, with `kind` either
  `CloudProvider` or `K8SCluster`.
- The Casbin resource is `connectors`, with object `namespace/name` like the list already
  uses, and actions get, create, update and delete.
- Request and response bodies mirror the CRD specs. The response carries metadata, spec,
  full status, ownership, the plans that use it, and a clean YAML export.
- Ownership: GitOps-managed connectors are refused for update and delete with
  `409 gitops_managed`. Created connectors are stamped `app.kubernetes.io/managed-by` and
  `app.kubernetes.io/part-of: hibernator`, like plans.
- Updates are conditional on `metadata.resourceVersion`, like plans.
- Delete protection: `409 connector_in_use` when any HibernatePlan target's `connectorRef`
  matches kind, name and namespace (an omitted namespace means the plan's own), or, for a
  CloudProvider, any K8SCluster's `providerRef` matches. The check lists across all
  namespaces. The response names the plans and clusters the caller may see and reports the
  rest as a count, so it never leaks names the caller cannot read.
- Server-side validation: AWS needs account ID, region and at least one auth method
  (matching the admission webhook); a K8SCluster needs exactly one of `eks`, `gke` or `k8s`;
  `k8s` needs exactly one of a kubeconfig Secret or in-cluster; `eks` needs `providerRef`.

### UI

- Navigation: Status Board, Connectors, Timeline, Upcoming, Exceptions.
- `/connectors`, `/connectors/new`, `/connectors/{kind}/{namespace}/{name}` and its `edit`.
- Live updates come from the existing fleet SSE stream, which already emits
  `connector.updated` and `connector.deleted`.
- Delete is disabled with an explanation while the connector is in use, and the page also
  handles the API's `409` if a plan starts using it in the meantime.
- GitOps-managed connectors are read-only with the ownership badge, as plans are.

## Calls left to the builder

Recorded in the implementation report and the code: exact schema names, the `usedBy` shape,
whether K8SCluster `providerRef` counts as a reference (it does, because deleting the
CloudProvider breaks the cluster connector), the form layout, and the empty-state wording.
