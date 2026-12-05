# Route classification refactor (design)

Status: implemented. Size: small change (one package, behavior-preserving).

## Intent and why

`classifyRoute` in `internal/api/auth/middleware.go` maps `(method, path)` to an
authorization decision for the hibernator console API. It is the authorization gate, and
it is hard to read: it dispatches on segment count into `classifySingleSegmentRoute`,
`classifyTwoSegmentRoute`, ... and the 4- and 5-segment cases branch again on
`parts[0] == "plans"`, `parts[3] == "restore"`. The URL shape lives in comments, helpers
take positional string arguments, and one resource (plans) is spread over five functions.
Adding a classification means choosing the right helper and repeating the
method-to-action switch.

Goal: the same decisions, expressed as a table that reads like the OpenAPI paths, in a
dedicated `internal/api/auth/route.go`, with a named extension point for new kinds of
classification.

## Goals

- Every `(method, path)` yields exactly the decision it yields today.
- The whole URL-to-permission policy is readable in one place.
- A new route that fits an existing mode is one table row. A new kind of check is one new
  type, with no edits to existing code.
- A test fails when an OpenAPI operation has no route row, or a row matches no operation.

## Non-goals and anti-goals

- No change to what any route allows or denies. A decision that changes is a bug, even if
  the new answer looks more sensible.
- No change to `Middleware.Handler`'s enforcement flow (`routeModeDeny`,
  `AuthenticatedOnly`, `Scoped`, `Collection` switch), the healthz bypass, token
  handling, path-traversal check, or Casbin policy.
- No new dependency. No change to `openapi.yaml`, `gen.go`, or the `Resource*` /
  `Action*` constants.
- Anti-goal: an unmatched or half-matched path must never become less strict than today.
  Default stays deny.

## Constraints

- Fails closed: no matching row means `routeModeDeny` (403).
- The caller passes `path.Clean(r.URL.Path)`. Empty segments and anything outside
  `/api/v1/` are denied, as today.
- `PlanActions()` stays exported (`internal/api/server/server.go:285` uses it).
- Existing tests (`TestClassify*`, `TestMiddlewareAuthNAndAuthZ`) pass unchanged. They are
  the characterization suite.

## Approaches considered

- **A. Declarative route table (chosen).** Rules are data. A generic matcher walks them.
- **B. One classifier type per resource.** Groups code by resource, but each classifier
  stays imperative segment-juggling. Modest readability gain.
- **C. Reuse `http.ServeMux` as the matcher.** Same matching as the real router, but path
  values exist only inside dispatch and the mux normalizes paths its own way. Hard to
  prove behavior-preserving on a security gate.

Chosen: A, named by these patterns:

| Pattern | Kind | Role |
|---|---|---|
| Strategy | Behavioral | `decider` interface (`Decide(params) routeDecision`). Implementations: `authenticatedOnly`, `collection`, `scoped`. |
| Chain of Responsibility | Behavioral | `classifyRoute` walks the ordered rules. First rule whose method and pattern match decides. No match falls through to deny. |
| Decorator | Structural | Special cases wrap a decider: a guard that can veto (connector `{kind}` allowlist), and an action mapper (`cancel-override` becomes `override`). |

## Design

`route.go` holds the route model and everything specific to it:

- The model: `routeAuthMode`, `routeDecision`, `params`, `decider`, `rule`, `pattern`.
- A pattern parser (run once at package init) for strings like
  `/plans/{namespace}/{name}/actions/{action}`. A `{param}` segment matches any non-empty
  segment and captures it. A literal segment matches exactly.
- `classifyRoute(method, cleanPath string) routeDecision`: same signature and package
  visibility as today, so the middleware call site is unchanged.
- Deciders and decorators: `authenticatedOnly()`, `collection(resource, action)`,
  `scoped(resource, action)` (object is `{namespace}/{name}` from params, or an explicit
  param list for logs), `withGuard(param, predicate, inner)`,
  `withActionMap(param, mapping, inner)`.
- The plan-action mapping (`planActionCasbinAction`) and `PlanActions()`.
- `routeTable`: the policy. Today's policy, which the table must reproduce exactly:

| Method | Pattern | Decision |
|---|---|---|
| GET | `/me`, `/executors` | authenticated only |
| POST | `/executors/{type}/validate` | authenticated only |
| GET | `/status-board`, `/stream/events` | collection, statusboard, get |
| GET | `/timeline`, `/events/upcoming` | collection, timeline, get |
| GET, POST | `/connectors`, `/plans`, `/exceptions` | collection, get / create |
| GET, PUT, DELETE | `/plans/{namespace}/{name}`, `/exceptions/{namespace}/{name}` | scoped, get / update / delete |
| GET, PUT, DELETE | `/connectors/{kind}/{namespace}/{name}` | scoped, connectors, kind in {CloudProvider, K8SCluster} |
| GET | `/plans/{namespace}/{name}/restore` | scoped, restore, get |
| GET | `/plans/{namespace}/{name}/restore/export` | scoped, restore, get |
| POST | `/plans/{namespace}/{name}/restore/changes` | scoped, restore, update |
| POST | `/plans/{namespace}/{name}/actions/{action}` | scoped, plans, mapped action (unknown action denied) |
| GET | `/stream/logs/{namespace}/{plan}/{executionId}` | scoped, logs, get, object `{namespace}/{plan}` |

Everything else is denied. All paths are under `/api/v1/`.

`middleware.go` keeps the `Resource*` / `Action*` constants, the middleware, and the
healthz bypass. The old `classify*` helpers and the types move out.

Tests: the existing classify tests move to `route_test.go` unchanged. New tests:

- A coverage test that parses `api/openapi/v1/openapi.yaml` and fails if an operation
  (other than the healthz bypass) has no matching rule, or a rule matches no operation.
- A table-structure test: patterns parse, no two rules are identical in `(method,
  pattern)`.

## Left to the builder

- Exact names and file-internal layout, within the patterns above.
- Whether `params` is a map or a small struct.
- How the coverage test reads the spec. `sigs.k8s.io/yaml` is already a direct
  dependency (`go.mod:54`), so no new module is needed.
- Rule order where patterns overlap (none do today; keep literals before params if one
  appears).
- Before deleting the old `classifyRoute`, run a one-off equivalence check: generate
  method x path combinations (known routes, near-misses, wrong methods, empty segments,
  extra segments) and assert old and new agree. Remove the old code and the check once
  green.

## Calls (agreed 2026-12-06)

- Keep the spec-coverage test as is. It compares raw pattern strings against
  `api/openapi/v1/openapi.yaml`, so it depends on that file's location and a spec-side
  parameter rename fails it. Accepted: it fails loudly and safely.
- `Resource*` / `Action*` constants stay in `middleware.go`. They are the Casbin
  permission vocabulary, not route-specific.
- The healthz bypass stays in `Handler`, not in the route table. The table's modes all run
  after authentication, and a public mode would reorder `Handler`, which is a non-goal.
